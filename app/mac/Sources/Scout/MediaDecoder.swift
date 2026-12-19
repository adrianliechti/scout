// WebCodecs decoders: the page's VideoDecoders and AudioDecoders hand the
// window their samples (scout.h's decoder callbacks). VideoToolbox decodes
// the video to NV12 pictures, AudioToolbox the audio to float samples,
// and a decoder reports each sample back to the engine, in the order
// given, on its own queue: scout_decoder_picture, scout_decoder_audio or
// scout_decoder_skipped.

import AudioToolbox
import CoreMedia
import CoreVideo
import Foundation
import ScoutEngine
import VideoToolbox

final class MediaDecoder {
    let id: Int32
    private let video: Bool
    private let queue: DispatchQueue
    /// (the engine's goroutines reformat it; the queue decodes with it)
    private let formatLock = NSLock()
    private var format: CMFormatDescription?
    private var session: VTDecompressionSession?
    private var sessionFormat: CMFormatDescription?
    private var converter: AudioConverterRef?
    private var converterFormat: CMFormatDescription?
    private var output = AudioStreamBasicDescription()
    private var closed = false

    /// decodes says whether a track's samples are decoded here (its
    /// configuration may be missing): what MediaPlayer plays.
    static func decodes(_ t: scout_media_track) -> Bool {
        switch t.format.map({ String(cString: $0) }) ?? "" {
        case "avc1", "avc3", "hvc1", "hev1": return true
        case "vp09": return VTIsHardwareDecodeSupported(MediaPlayer.vp9)
        case "av01": return VTIsHardwareDecodeSupported(MediaPlayer.av1)
        case "mp4a": return [0x40, 0x66, 0x67, 0x68, 0x69, 0x6B].contains(t.object_type)
        case ".mp3", "Opus": return true
        default: return false
        }
    }

    /// init reads the track, valid during the engine's call.
    init(id: Int32, track t: scout_media_track) {
        self.id = id
        video = t.kind == Int32(SCOUT_TRACK_VIDEO)
        queue = DispatchQueue(label: "scout.decoder.\(id)", qos: .userInitiated)
        format = video ? MediaPlayer.videoFormat(t) : MediaPlayer.audioFormat(t)
    }

    /// reformat changes the format of the samples given next.
    func reformat(_ t: scout_media_track) {
        let f = video ? MediaPlayer.videoFormat(t) : MediaPlayer.audioFormat(t)
        formatLock.lock()
        format = f
        formatLock.unlock()
    }

    /// decode copies a sample (valid during the engine's call) and decodes
    /// it on the decoder's queue.
    func decode(_ s: scout_media_sample) {
        formatLock.lock()
        let format = self.format
        formatLock.unlock()
        let id = self.id
        guard let format, let buffer = MediaPlayer.sampleBuffer(s, format: format, timescale: 1_000_000, video: video) else {
            queue.async { [self] in
                if !closed { scout_decoder_skipped(id) }
            }
            return
        }
        let pts = s.pts
        queue.async { [self] in
            guard !closed else { return }
            if video {
                decodeVideo(buffer, format)
            } else {
                decodeAudio(buffer, format, pts: pts)
            }
        }
    }

    /// flush reports what was given, then that it has.
    func flush() {
        queue.async { [self] in
            guard !closed else { return }
            if let session {
                VTDecompressionSessionFinishDelayedFrames(session)
                VTDecompressionSessionWaitForAsynchronousFrames(session)
            }
            scout_decoder_flushed(id)
        }
    }

    func close() {
        queue.async { [self] in
            closed = true
            if let session {
                VTDecompressionSessionInvalidate(session)
            }
            session = nil
            if let converter {
                AudioConverterDispose(converter)
            }
            converter = nil
        }
    }

    // MARK: Video

    private func decodeVideo(_ buffer: CMSampleBuffer, _ format: CMFormatDescription) {
        if let session, sessionFormat !== format, !VTDecompressionSessionCanAcceptFormatDescription(session, formatDescription: format) {
            VTDecompressionSessionWaitForAsynchronousFrames(session)
            VTDecompressionSessionInvalidate(session)
            self.session = nil
        }
        if session == nil {
            let attributes: [String: Any] = [
                kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
                kCVPixelBufferIOSurfacePropertiesKey as String: [String: Any](),
            ]
            var s: VTDecompressionSession?
            let status = VTDecompressionSessionCreate(allocator: kCFAllocatorDefault, formatDescription: format, decoderSpecification: nil,
                                                      imageBufferAttributes: attributes as CFDictionary, outputCallback: nil,
                                                      decompressionSessionOut: &s)
            guard status == noErr, let s else {
                closed = true
                scout_decoder_failed(id, "The decoder could not be created.")
                return
            }
            session = s
        }
        sessionFormat = format
        guard let session else { return }
        let id = self.id
        // (synchronous: the handler runs before DecodeFrame returns)
        let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: buffer, flags: [], infoFlagsOut: nil) { status, info, image, pts, _ in
            if status != noErr {
                scout_decoder_failed(id, "Decoding error.")
            } else if let image, !info.contains(.frameDropped) {
                MediaDecoder.report(id, image, timestamp: CMTimeConvertScale(pts, timescale: 1_000_000, method: .roundHalfAwayFromZero).value)
            } else {
                scout_decoder_skipped(id)
            }
        }
        if status != noErr {
            closed = true
            scout_decoder_failed(id, "Decoding error.")
        }
    }

    /// report gives the engine a picture: its NV12 planes, visible part
    /// and color space.
    private static func report(_ id: Int32, _ image: CVImageBuffer, timestamp: Int64) {
        guard CVPixelBufferGetPlaneCount(image) == 2,
              CVPixelBufferLockBaseAddress(image, .readOnly) == kCVReturnSuccess else {
            scout_decoder_skipped(id)
            return
        }
        defer { CVPixelBufferUnlockBaseAddress(image, .readOnly) }
        var p = scout_picture()
        p.timestamp = timestamp
        p.width = Int32(CVPixelBufferGetWidth(image))
        p.height = Int32(CVPixelBufferGetHeight(image))
        let clean = CVImageBufferGetCleanRect(image).integral
        if clean.width > 0, clean.height > 0 {
            p.visible = (Int32(clean.minX), Int32(clean.minY), Int32(clean.width), Int32(clean.height))
        }
        let display = CVImageBufferGetDisplaySize(image)
        if display.width > 0, display.height > 0 {
            p.display_width = Int32(display.width.rounded())
            p.display_height = Int32(display.height.rounded())
        }
        p.planes = 2
        func plane(_ i: Int) -> (UnsafePointer<UInt8>?, Int32, Int32) {
            let base = CVPixelBufferGetBaseAddressOfPlane(image, i).map { UnsafePointer($0.assumingMemoryBound(to: UInt8.self)) }
            let stride = CVPixelBufferGetBytesPerRowOfPlane(image, i)
            return (base, Int32(stride), Int32(stride * CVPixelBufferGetHeightOfPlane(image, i)))
        }
        let y = plane(0), uv = plane(1)
        p.data = (y.0, uv.0, nil, nil)
        p.stride = (y.1, uv.1, 0, 0)
        p.size = (y.2, uv.2, 0, 0)
        p.full_range = 0 // (420v: video range)
        let (matrix, primaries, transfer) = colorSpace(image)
        "NV12".withCString { format in
            matrix.withCString { m in
                primaries.withCString { pr in
                    transfer.withCString { tr in
                        p.format = format
                        p.matrix = m
                        p.primaries = pr
                        p.transfer = tr
                        scout_decoder_picture(id, &p)
                    }
                }
            }
        }
    }

    /// colorSpace names a picture's matrix, primaries and transfer as
    /// VideoColorSpace does ("" unknown).
    private static func colorSpace(_ image: CVImageBuffer) -> (String, String, String) {
        func name(_ key: CFString, _ names: [String: String]) -> String {
            (CVBufferCopyAttachment(image, key, nil) as? String).flatMap { names[$0] } ?? ""
        }
        return (name(kCVImageBufferYCbCrMatrixKey, matrices), name(kCVImageBufferColorPrimariesKey, primaries),
                name(kCVImageBufferTransferFunctionKey, transfers))
    }

    private static let matrices: [String: String] = [
        kCVImageBufferYCbCrMatrix_ITU_R_709_2 as String: "bt709",
        kCVImageBufferYCbCrMatrix_ITU_R_601_4 as String: "smpte170m",
        kCVImageBufferYCbCrMatrix_ITU_R_2020 as String: "bt2020-ncl",
    ]
    private static let primaries: [String: String] = [
        kCVImageBufferColorPrimaries_ITU_R_709_2 as String: "bt709",
        kCVImageBufferColorPrimaries_SMPTE_C as String: "smpte170m",
        kCVImageBufferColorPrimaries_EBU_3213 as String: "bt470bg",
        kCVImageBufferColorPrimaries_ITU_R_2020 as String: "bt2020",
        kCVImageBufferColorPrimaries_P3_D65 as String: "smpte432",
    ]
    private static let transfers: [String: String] = [
        kCVImageBufferTransferFunction_ITU_R_709_2 as String: "bt709",
        kCVImageBufferTransferFunction_sRGB as String: "iec61966-2-1",
        kCVImageBufferTransferFunction_SMPTE_ST_2084_PQ as String: "pq",
        kCVImageBufferTransferFunction_ITU_R_2100_HLG as String: "hlg",
        kCVImageBufferTransferFunction_Linear as String: "linear",
    ]

    // MARK: Audio

    /// The packet the converter's input callback gives, once.
    private struct AudioInput {
        var data: UnsafeMutableRawPointer?
        var size: UInt32
        var channels: UInt32
        var description: UnsafeMutablePointer<AudioStreamPacketDescription>
        var given: Bool
    }

    /// (the input callback's status once it has given its packet)
    private static let noMoreInput: OSStatus = 0x6E6F_6D6F // 'nomo'

    private func decodeAudio(_ buffer: CMSampleBuffer, _ format: CMFormatDescription, pts: Int64) {
        if converter == nil || converterFormat !== format {
            if let converter {
                AudioConverterDispose(converter)
            }
            converter = nil
            guard let input = CMAudioFormatDescriptionGetStreamBasicDescription(format) else {
                scout_decoder_skipped(id)
                return
            }
            let channels = max(input.pointee.mChannelsPerFrame, 1)
            output = AudioStreamBasicDescription(mSampleRate: input.pointee.mSampleRate, mFormatID: kAudioFormatLinearPCM,
                                                 mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked | kAudioFormatFlagIsNonInterleaved,
                                                 mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4,
                                                 mChannelsPerFrame: channels, mBitsPerChannel: 32, mReserved: 0)
            var c: AudioConverterRef?
            guard AudioConverterNew(input, &output, &c) == noErr, let c else {
                closed = true
                scout_decoder_failed(id, "The decoder could not be created.")
                return
            }
            var cookieSize = 0
            if let cookie = CMAudioFormatDescriptionGetMagicCookie(format, sizeOut: &cookieSize), cookieSize > 0 {
                _ = AudioConverterSetProperty(c, kAudioConverterDecompressionMagicCookie, UInt32(cookieSize), cookie)
            }
            converter = c
            converterFormat = format
        }
        guard let converter, let block = CMSampleBufferGetDataBuffer(buffer) else {
            scout_decoder_skipped(id)
            return
        }
        var length = 0
        var bytes: UnsafeMutablePointer<CChar>?
        guard CMBlockBufferGetDataPointer(block, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &length, dataPointerOut: &bytes) == kCMBlockBufferNoErr,
              let bytes else {
            scout_decoder_skipped(id)
            return
        }
        let description = UnsafeMutablePointer<AudioStreamPacketDescription>.allocate(capacity: 1)
        defer { description.deallocate() }
        description.pointee = AudioStreamPacketDescription(mStartOffset: 0, mVariableFramesInPacket: 0, mDataByteSize: UInt32(length))
        var input = AudioInput(data: UnsafeMutableRawPointer(bytes), size: UInt32(length), channels: output.mChannelsPerFrame,
                               description: description, given: false)
        // a packet decodes to at most 8192 frames (AAC 2048, MP3 1152, Opus 5760)
        let capacity = 8192
        let channels = Int(output.mChannelsPerFrame)
        var samples = [Float](repeating: 0, count: capacity * channels)
        var frames = UInt32(capacity)
        let status: OSStatus = samples.withUnsafeMutableBufferPointer { out in
            let list = AudioBufferList.allocate(maximumBuffers: channels)
            defer { free(list.unsafeMutablePointer) }
            for c in 0..<channels {
                list[c] = AudioBuffer(mNumberChannels: 1, mDataByteSize: UInt32(capacity * 4),
                                      mData: UnsafeMutableRawPointer(out.baseAddress! + c * capacity))
            }
            return withUnsafeMutablePointer(to: &input) { inputPointer in
                AudioConverterFillComplexBuffer(converter, { _, packets, data, descriptions, user in
                    let input = user!.assumingMemoryBound(to: AudioInput.self)
                    if input.pointee.given {
                        packets.pointee = 0
                        return MediaDecoder.noMoreInput
                    }
                    input.pointee.given = true
                    packets.pointee = 1
                    data.pointee.mNumberBuffers = 1
                    data.pointee.mBuffers.mData = input.pointee.data
                    data.pointee.mBuffers.mDataByteSize = input.pointee.size
                    data.pointee.mBuffers.mNumberChannels = input.pointee.channels
                    descriptions?.pointee = input.pointee.description
                    return noErr
                }, inputPointer, &frames, list.unsafeMutablePointer, nil)
            }
        }
        if status != noErr && status != MediaDecoder.noMoreInput {
            closed = true
            scout_decoder_failed(id, "Decoding error.")
            return
        }
        if frames == 0 {
            scout_decoder_skipped(id)
            return
        }
        // planar: each channel's frames after the one before
        let n = Int(frames)
        var planar = [Float](repeating: 0, count: n * channels)
        for c in 0..<channels {
            for i in 0..<n {
                planar[c * n + i] = samples[c * capacity + i]
            }
        }
        planar.withUnsafeBufferPointer { p in
            scout_decoder_audio(id, pts, output.mSampleRate, Int32(channels), p.baseAddress, Int32(n))
        }
    }
}
