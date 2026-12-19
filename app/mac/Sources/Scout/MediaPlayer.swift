// Media players: the engine plays its page's audio and video elements in
// players the window opens (scout.h's media callbacks). It gives a player
// the coded samples of its tracks, ahead of the player's clock, which it
// sets; AVFoundation decodes them (VideoToolbox, AudioToolbox) and
// presents them on that clock: the video in an AVSampleBufferDisplayLayer,
// which the page view places where the page's video layer is, the audio
// through an AVSampleBufferAudioRenderer.

import AVFoundation
import CoreMedia
import QuartzCore
import ScoutEngine
import VideoToolbox

/// A track of a player, and the format description of its samples (nil:
/// a format AVFoundation doesn't decode, whose samples are dropped).
private struct PlayerTrack {
    var video: Bool
    var timescale: Int32
    var format: CMFormatDescription?
}

final class MediaPlayer {
    let id: Int32
    /// The video's frames, for the page view to place; nil without video.
    let displayLayer: AVSampleBufferDisplayLayer?
    private let video: AVSampleBufferVideoRenderer?
    private let audio: AVSampleBufferAudioRenderer?
    private let synchronizer = AVSampleBufferRenderSynchronizer()
    /// The renderers are fed and driven on this queue, in the order of the
    /// engine's calls.
    private let queue: DispatchQueue
    /// (the engine's goroutines read and reformat them)
    private let tracksLock = NSLock()
    private var tracks: [PlayerTrack]
    private var rate: Float = 0
    private var closed = false

    /// init reads the tracks, valid during the engine's call.
    init(id: Int32, tracks list: UnsafeBufferPointer<scout_media_track>) {
        self.id = id
        queue = DispatchQueue(label: "scout.media.\(id)", qos: .userInteractive)
        var tracks: [PlayerTrack] = []
        var hasVideo = false, hasAudio = false
        for t in list {
            let isVideo = t.kind == Int32(SCOUT_TRACK_VIDEO)
            let format = isVideo ? MediaPlayer.videoFormat(t) : MediaPlayer.audioFormat(t)
            if format != nil {
                hasVideo = hasVideo || isVideo
                hasAudio = hasAudio || !isVideo
            }
            tracks.append(PlayerTrack(video: isVideo, timescale: Int32(clamping: Int64(max(t.timescale, 1))), format: format))
        }
        self.tracks = tracks
        if hasVideo {
            // (on an engine goroutine's thread, which has no run loop to
            // commit an implicit transaction)
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            let layer = AVSampleBufferDisplayLayer()
            layer.videoGravity = .resizeAspect
            layer.anchorPoint = .zero
            layer.isHidden = true
            CATransaction.commit()
            displayLayer = layer
            video = layer.sampleBufferRenderer
        } else {
            displayLayer = nil
            video = nil
        }
        audio = hasAudio ? AVSampleBufferAudioRenderer() : nil
        if let video { synchronizer.addRenderer(video) }
        if let audio { synchronizer.addRenderer(audio) }
    }

    // MARK: Formats

    /// The codec types VideoToolbox decodes VP9 and AV1 as.
    static let vp9: CMVideoCodecType = 0x7670_3039 // 'vp09'
    static let av1: CMVideoCodecType = 0x6176_3031 // 'av01'

    /// players are what the window plays, for scout_set_players: H.264,
    /// HEVC, AAC and MP3 in MP4; VP9 (Apple's supplemental decoder) and
    /// AV1 where the Mac decodes them in hardware, in MP4 and WebM; Opus;
    /// MP3 files.
    static func players() -> (video: String, audio: String) {
        VTRegisterSupplementalVideoDecoderIfAvailable(vp9)
        let audio = ["mp4a.40.2", "mp4a.40.5", "mp4a.40.29", "mp4a.40.34", "mp3", "opus"]
        var mp4 = ["avc1", "avc3", "hvc1", "hev1"]
        var webm: [String] = []
        if VTIsHardwareDecodeSupported(vp9) {
            mp4.append("vp09")
            webm += ["vp9", "vp09"]
        }
        if VTIsHardwareDecodeSupported(av1) {
            mp4.append("av01")
            webm += ["av1", "av01"]
        }
        func list(_ codecs: [String]) -> String { codecs.joined(separator: ",") }
        var video = "video/mp4:\(list(mp4 + audio));video/quicktime:\(list(mp4 + audio))"
        if !webm.isEmpty {
            video += ";video/webm:\(list(webm + ["opus"]))"
        }
        return (video, "audio/mp4:\(list(audio));audio/x-m4a;audio/webm:opus;audio/mpeg;audio/mp3")
    }

    /// reformat changes the format of a track's samples, from the next
    /// ones enqueued (a media source's new initialization segment).
    func reformat(track index: Int, _ t: scout_media_track) {
        let isVideo = t.kind == Int32(SCOUT_TRACK_VIDEO)
        let format = isVideo ? MediaPlayer.videoFormat(t) : MediaPlayer.audioFormat(t)
        tracksLock.lock()
        if index >= 0, index < tracks.count, tracks[index].video == isVideo {
            tracks[index].format = format
        }
        tracksLock.unlock()
    }

    /// The format description of a video track: its decoder configuration
    /// record as the sample description's extension atom.
    static func videoFormat(_ t: scout_media_track) -> CMFormatDescription? {
        guard let format = t.format.map({ String(cString: $0) }), let box = t.config_box.map({ String(cString: $0) }),
              let config = t.config, t.config_size > 0 else { return nil }
        let codec: CMVideoCodecType
        switch format {
        case "avc1", "avc3": codec = kCMVideoCodecType_H264
        case "hvc1", "hev1": codec = kCMVideoCodecType_HEVC
        case "av01": codec = av1 // (where VideoToolbox decodes AV1)
        case "vp09": codec = vp9 // (its configuration, vpcC, from the stream's key frames)
        default: return nil
        }
        let atoms: [String: Any] = [box: Data(bytes: config, count: Int(t.config_size))]
        let extensions: [String: Any] = [kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms as String: atoms]
        let w = t.coded_width > 0 ? t.coded_width : t.width, h = t.coded_height > 0 ? t.coded_height : t.height
        var desc: CMFormatDescription?
        let status = CMVideoFormatDescriptionCreate(allocator: kCFAllocatorDefault, codecType: codec, width: w, height: h,
                                                    extensions: extensions as CFDictionary, formatDescriptionOut: &desc)
        return status == noErr ? desc : nil
    }

    /// The format description of an audio track: AAC, whose magic cookie
    /// is the track's ES_Descriptor, MP3, or Opus.
    static func audioFormat(_ t: scout_media_track) -> CMFormatDescription? {
        let codec = t.codec.map { String(cString: $0) } ?? ""
        var asbd = AudioStreamBasicDescription()
        asbd.mSampleRate = t.sample_rate > 0 ? t.sample_rate : 44100
        asbd.mChannelsPerFrame = UInt32(max(t.channels, 1))
        var cookie: Data?
        if codec == "opus" {
            // the Opus identification header (OpusHead) is the cookie
            asbd.mFormatID = kAudioFormatOpus
            asbd.mSampleRate = 48000
            asbd.mFramesPerPacket = 960 // (20 ms, what streams use)
            if let c = t.config, t.config_size > 0 {
                cookie = Data(bytes: c, count: Int(t.config_size))
            }
        } else {
            switch t.object_type {
            case 0x40, 0x66, 0x67, 0x68: // AAC
                switch codec {
                case "mp4a.40.5":
                    asbd.mFormatID = kAudioFormatMPEG4AAC_HE
                    asbd.mFramesPerPacket = 2048
                case "mp4a.40.29":
                    asbd.mFormatID = kAudioFormatMPEG4AAC_HE_V2
                    asbd.mFramesPerPacket = 2048
                default:
                    asbd.mFormatID = kAudioFormatMPEG4AAC
                    asbd.mFramesPerPacket = 1024
                }
                if let c = t.config, t.config_size > 0 {
                    cookie = Data(bytes: c, count: Int(t.config_size))
                }
            case 0x69, 0x6B: // MPEG audio
                asbd.mFormatID = kAudioFormatMPEGLayer3
                asbd.mFramesPerPacket = asbd.mSampleRate < 32000 ? 576 : 1152 // (MPEG-2's frames are half as long)
            default:
                guard codec == "mp3" else { return nil }
                asbd.mFormatID = kAudioFormatMPEGLayer3
                asbd.mFramesPerPacket = asbd.mSampleRate < 32000 ? 576 : 1152
            }
        }
        var desc: CMFormatDescription?
        var status: OSStatus = noErr
        if let cookie {
            cookie.withUnsafeBytes { raw in
                status = CMAudioFormatDescriptionCreate(allocator: kCFAllocatorDefault, asbd: &asbd, layoutSize: 0, layout: nil,
                                                        magicCookieSize: raw.count, magicCookie: raw.baseAddress,
                                                        extensions: nil, formatDescriptionOut: &desc)
            }
        } else {
            status = CMAudioFormatDescriptionCreate(allocator: kCFAllocatorDefault, asbd: &asbd, layoutSize: 0, layout: nil,
                                                    magicCookieSize: 0, magicCookie: nil, extensions: nil, formatDescriptionOut: &desc)
        }
        return status == noErr ? desc : nil
    }

    // MARK: The engine's calls

    /// enqueue copies samples of a track (valid during the engine's call)
    /// into sample buffers, and queues them for its renderer.
    func enqueue(track index: Int, samples: UnsafeBufferPointer<scout_media_sample>) {
        tracksLock.lock()
        let track = index >= 0 && index < tracks.count ? tracks[index] : nil
        tracksLock.unlock()
        guard let track, track.format != nil else { return }
        var buffers: [CMSampleBuffer] = []
        buffers.reserveCapacity(samples.count)
        for s in samples {
            if let format = track.format, let b = MediaPlayer.sampleBuffer(s, format: format, timescale: track.timescale, video: track.video) {
                buffers.append(b)
            }
        }
        queue.async { [self] in
            guard !closed else { return }
            if track.video, let video {
                if video.status == .failed {
                    video.flush() // (a decoding error: start again at the next key frame)
                }
                buffers.forEach(video.enqueue)
            } else if !track.video, let audio {
                if audio.status == .failed {
                    audio.flush()
                }
                buffers.forEach(audio.enqueue)
            }
        }
    }

    /// sampleBuffer copies a sample (valid during the engine's call) into
    /// a sample buffer of a format, its times in timescale units.
    static func sampleBuffer(_ s: scout_media_sample, format: CMFormatDescription, timescale: Int32, video: Bool) -> CMSampleBuffer? {
        guard let data = s.data, s.size > 0 else { return nil }
        let size = Int(s.size)
        var block: CMBlockBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(allocator: kCFAllocatorDefault, memoryBlock: nil, blockLength: size,
                                                 blockAllocator: kCFAllocatorDefault, customBlockSource: nil, offsetToData: 0,
                                                 dataLength: size, flags: kCMBlockBufferAssureMemoryNowFlag,
                                                 blockBufferOut: &block) == kCMBlockBufferNoErr,
              let block,
              CMBlockBufferReplaceDataBytes(with: data, blockBuffer: block, offsetIntoDestination: 0, dataLength: size) == kCMBlockBufferNoErr
        else { return nil }
        var timing = CMSampleTimingInfo(duration: CMTime(value: CMTimeValue(s.duration), timescale: timescale),
                                        presentationTimeStamp: CMTime(value: s.pts, timescale: timescale),
                                        decodeTimeStamp: CMTime(value: s.dts, timescale: timescale))
        var sampleSize = size
        var buffer: CMSampleBuffer?
        guard CMSampleBufferCreateReady(allocator: kCFAllocatorDefault, dataBuffer: block, formatDescription: format,
                                        sampleCount: 1, sampleTimingEntryCount: 1, sampleTimingArray: &timing,
                                        sampleSizeEntryCount: 1, sampleSizeArray: &sampleSize, sampleBufferOut: &buffer) == noErr,
              let buffer
        else { return nil }
        if video {
            if s.sync == 0 || s.preroll != 0,
               let attachments = CMSampleBufferGetSampleAttachmentsArray(buffer, createIfNecessary: true) as NSArray?,
               let dict = attachments.firstObject as? NSMutableDictionary {
                if s.sync == 0 {
                    dict[kCMSampleAttachmentKey_NotSync] = true
                }
                if s.preroll != 0 {
                    dict[kCMSampleAttachmentKey_DoNotDisplay] = true
                }
            }
        } else if s.preroll != 0 {
            // decoded (the next frame overlaps it), not heard
            CMSetAttachment(buffer, key: kCMSampleBufferAttachmentKey_TrimDurationAtStart,
                            value: CMTimeCopyAsDictionary(timing.duration, allocator: kCFAllocatorDefault),
                            attachmentMode: kCMAttachmentMode_ShouldNotPropagate)
        }
        return buffer
    }

    /// flush drops the samples queued (a seek: those of the new position
    /// follow).
    func flush() {
        queue.async { [self] in
            guard !closed else { return }
            video?.flush()
            audio?.flush()
        }
    }

    /// setPlayback sets the clock (the media's position in seconds, and the
    /// rate: 0 stopped) and the volume. A clock that runs on, as the
    /// engine's does, is left alone.
    func setPlayback(time: Double, rate: Double, volume: Double, muted: Bool) {
        queue.async { [self] in
            guard !closed else { return }
            audio?.volume = Float(volume)
            audio?.isMuted = muted
            let r = Float(rate)
            let now = synchronizer.currentTime().seconds
            if r != self.rate || r == 0 || !now.isFinite || abs(now - time) > 0.1 {
                synchronizer.setRate(r, time: CMTime(seconds: time, preferredTimescale: 90000))
                self.rate = r
            }
        }
    }

    func close() {
        queue.async { [self] in
            guard !closed else { return }
            closed = true
            synchronizer.setRate(0, time: .zero)
            if let video {
                video.flush()
                synchronizer.removeRenderer(video, at: .zero, completionHandler: nil)
            }
            if let audio {
                audio.flush()
                synchronizer.removeRenderer(audio, at: .zero, completionHandler: nil)
            }
        }
    }
}
