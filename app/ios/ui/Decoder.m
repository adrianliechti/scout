#import <AVFAudio/AVAudioConverter.h>
#import <VideoToolbox/VTDecompressionSession.h>
#import "media.h"
#import "engine.h"

// WebCodecs requests run in order off the page and UI threads. The page
// bounds the number of outstanding samples and reorders decoded pictures.
@interface ScoutDecoder : NSObject
@property(nonatomic) uintptr_t output;
@property(nonatomic, strong) id format;
@property(nonatomic) VTDecompressionSessionRef video;
@property(nonatomic, strong) AVAudioConverter *audio;
@end

@implementation ScoutDecoder
- (void)dealloc {
    if (_video) {
        VTDecompressionSessionInvalidate(_video);
        CFRelease(_video);
    }
}

- (BOOL)configureVideo:(ScoutTrack)track codec:(NSString *)codec config:(NSData *)config {
    self.format = videoDescription(track, codec, config);
    if (!self.format) return NO;
    CMVideoDimensions size = CMVideoFormatDescriptionGetDimensions((__bridge CMVideoFormatDescriptionRef)self.format);
    if (size.width <= 0 || size.height <= 0 || (int64_t)size.width * size.height > 4096*2304) return NO;
    NSDictionary *attrs = @{(__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA)};
    return VTDecompressionSessionCreate(NULL, (__bridge CMVideoFormatDescriptionRef)self.format,
        NULL, (__bridge CFDictionaryRef)attrs, NULL, &_video) == noErr;
}

- (BOOL)configureAudio:(ScoutTrack)track codec:(NSString *)codec config:(NSData *)config {
    id desc = audioDescription(track, codec, config);
    if (!desc) return NO;
    CMAudioFormatDescriptionRef format = (__bridge CMAudioFormatDescriptionRef)desc;
    AVAudioFormat *from;
    BOOL opus = [codec isEqualToString:@"opus"];
    if (opus) {
        // Packets last 2.5 to 120 ms, and a stream can mix them. Without a
        // fixed length, one converter decodes them all and keeps its state.
        AudioStreamBasicDescription packets = *CMAudioFormatDescriptionGetStreamBasicDescription(format);
        packets.mFramesPerPacket = 0;
        from = [[AVAudioFormat alloc] initWithStreamDescription:&packets];
    } else {
        from = [[AVAudioFormat alloc] initWithCMAudioFormatDescription:format];
    }
    AVAudioFormat *to = [[AVAudioFormat alloc] initStandardFormatWithSampleRate:track.sampleRate channels:track.channels];
    if (!from || !to) return NO;
    self.audio = [[AVAudioConverter alloc] initFromFormat:from toFormat:to];
    if (config.length) self.audio.magicCookie = config;
    // Each chunk becomes audio of its length. The converter would otherwise
    // drop the first 2.5 ms.
    if (opus) self.audio.primeInfo = (AVAudioConverterPrimeInfo){0, 0};
    return self.audio != nil;
}

- (void)decodeVideo:(NSData *)packet sample:(ScoutSample)s {
    // With both asynchronous and temporal processing disabled, the callback
    // completes before DecodeFrame returns. The packet remains alive until then.
    CMBlockBufferRef data = NULL;
    size_t length = packet.length;
    OSStatus status = CMBlockBufferCreateWithMemoryBlock(NULL, (void *)packet.bytes, length,
        kCFAllocatorNull, NULL, 0, length, 0, &data);
    if (status != noErr) {
        ScoutDecoderFailed(_output, "Invalid video packet");
        return;
    }
    CMSampleTimingInfo timing = {s.duration ? CMTimeMake(s.duration, 1000000) : kCMTimeInvalid,
                                 CMTimeMake(s.pts, 1000000), kCMTimeInvalid};
    CMSampleBufferRef sample = NULL;
    status = CMSampleBufferCreateReady(NULL, data, (__bridge CMFormatDescriptionRef)self.format,
                                       1, 1, &timing, 1, &length, &sample);
    CFRelease(data);
    if (status != noErr) {
        ScoutDecoderFailed(_output, "Invalid video sample");
        return;
    }
    uintptr_t out = self.output;
    status = VTDecompressionSessionDecodeFrameWithOutputHandler(_video, sample, 0, NULL,
        ^(OSStatus err, VTDecodeInfoFlags flags, CVImageBufferRef image, CMTime pts, CMTime duration) {
            if (err != noErr) {
                ScoutDecoderFailed(out, "VideoToolbox could not decode the video frame");
            } else if (!image || (flags & kVTDecodeInfo_FrameDropped)) {
                ScoutDecoderSkipped(out);
            } else if (CVPixelBufferLockBaseAddress(image, kCVPixelBufferLock_ReadOnly) == kCVReturnSuccess) {
                ScoutPicture(out, s.pts, (int)CVPixelBufferGetWidth(image), (int)CVPixelBufferGetHeight(image),
                    (int)CVPixelBufferGetBytesPerRow(image), CVPixelBufferGetBaseAddress(image));
                CVPixelBufferUnlockBaseAddress(image, kCVPixelBufferLock_ReadOnly);
            } else {
                ScoutDecoderFailed(out, "Could not read the decoded video frame");
            }
        });
    CFRelease(sample);
    if (status != noErr) ScoutDecoderFailed(out, "VideoToolbox rejected the video frame");
}

- (void)decodeAudio:(NSData *)packet sample:(ScoutSample)s {
    AVAudioCompressedBuffer *input = [[AVAudioCompressedBuffer alloc] initWithFormat:self.audio.inputFormat
        packetCapacity:1 maximumPacketSize:packet.length];
    // The longest packet is 120 ms of Opus at 48 kHz.
    AVAudioPCMBuffer *pcm = [[AVAudioPCMBuffer alloc] initWithPCMFormat:self.audio.outputFormat frameCapacity:5760];
    if (!input || !pcm || input.byteCapacity < packet.length) {
        ScoutDecoderFailed(_output, "Could not allocate the audio packet");
        return;
    }
    input.packetCount = 1;
    input.byteLength = (uint32_t)packet.length;
    if (input.packetDescriptions) {
        input.packetDescriptions[0] = (AudioStreamPacketDescription){0, 0, input.byteLength};
    }
    memcpy(input.data, packet.bytes, packet.length);
    __block BOOL sent = NO;
    AVAudioConverterOutputStatus status = [self.audio convertToBuffer:pcm error:nil
        withInputFromBlock:^AVAudioBuffer *(AVAudioPacketCount requested, AVAudioConverterInputStatus *state) {
            if (sent) {
                *state = AVAudioConverterInputStatus_NoDataNow;
                return nil;
            }
            sent = YES;
            *state = AVAudioConverterInputStatus_HaveData;
            return input;
        }];
    if (status == AVAudioConverterOutputStatus_Error) {
        ScoutDecoderFailed(_output, "Could not decode the audio packet");
    } else if (!pcm.frameLength) {
        ScoutDecoderSkipped(_output);
    } else {
        ScoutAudio(_output, s.pts, pcm.format.sampleRate, pcm.format.channelCount, pcm.frameLength, (float **)pcm.floatChannelData);
    }
}
@end

static NSMutableDictionary<NSNumber *, ScoutDecoder *> *decoders;
static dispatch_queue_t codecQueue(void) {
    static dispatch_once_t once;
    static dispatch_queue_t queue;
    dispatch_once(&once, ^{
        queue = dispatch_queue_create("scout.codecs", DISPATCH_QUEUE_SERIAL);
        decoders = [NSMutableDictionary new];
    });
    return queue;
}

void configureDecoder(int64_t decoder, uintptr_t output, ScoutTrack track, int video,
                      const char *codec, const uint8_t *config, size_t length) {
    @autoreleasepool {
        NSString *name = [NSString stringWithUTF8String:codec].lowercaseString;
        NSData *extra = [NSData dataWithBytes:config length:length];
        dispatch_async(codecQueue(), ^{
            ScoutDecoder *d = [ScoutDecoder new];
            d.output = output ?: decoders[@(decoder)].output;
            if (!d.output) return;
            decoders[@(decoder)] = d;
            BOOL ok = video ? [d configureVideo:track codec:name config:extra]
                            : [d configureAudio:track codec:name config:extra];
            if (!ok) ScoutDecoderFailed(d.output, "Unsupported decoder configuration");
        });
    }
}

void decodeSample(int64_t decoder, ScoutSample sample, const uint8_t *bytes, size_t length) {
    @autoreleasepool {
        NSData *packet = [NSData dataWithBytes:bytes length:length];
        dispatch_async(codecQueue(), ^{
            @autoreleasepool {
                ScoutDecoder *d = decoders[@(decoder)];
                if (!d) return;
                if (!length) ScoutDecoderSkipped(d.output);
                else if (d.video) [d decodeVideo:packet sample:sample];
                else if (d.audio) [d decodeAudio:packet sample:sample];
            }
        });
    }
}

void flushDecoder(int64_t decoder) {
    dispatch_async(codecQueue(), ^{
        ScoutDecoder *d = decoders[@(decoder)];
        if (d) ScoutDecoderFlushed(d.output);
    });
}

void closeDecoder(int64_t decoder) {
    dispatch_async(codecQueue(), ^{
        ScoutDecoder *d = decoders[@(decoder)];
        [decoders removeObjectForKey:@(decoder)];
        if (d) ScoutDecoderClosed(d.output);
    });
}
