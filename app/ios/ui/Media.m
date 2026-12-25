#import <AVFoundation/AVSampleBufferAudioRenderer.h>
#import <AVFoundation/AVSampleBufferDisplayLayer.h>
#import <AVFoundation/AVSampleBufferRenderSynchronizer.h>
#import <AVFoundation/AVSampleBufferVideoRenderer.h>
#import <VideoToolbox/VTDecompressionSession.h>
#import <VideoToolbox/VTUtilities.h>
#import "media.h"

// The browser handles requests, source buffers, seeking and the playback
// clock. AVFoundation receives the encoded packets for the selected tracks.
int hasVP9(void) {
    if (@available(iOS 26.2, macCatalyst 26.2, *)) {
        VTRegisterSupplementalVideoDecoderIfAvailable(kCMVideoCodecType_VP9);
    }
    return VTIsHardwareDecodeSupported(kCMVideoCodecType_VP9);
}

int hasAV1(void) {
    return VTIsHardwareDecodeSupported(kCMVideoCodecType_AV1);
}

@interface ScoutStream : NSObject
@property(nonatomic) int32_t scale;
@property(nonatomic, strong) id format;
@property(nonatomic, strong) id<AVQueuedSampleBufferRendering> renderer;
@end
@implementation ScoutStream
@end

@interface ScoutPlayer : NSObject
@property(nonatomic, strong) AVSampleBufferRenderSynchronizer *clock;
@property(nonatomic, strong) AVSampleBufferVideoRenderer *video;
@property(nonatomic, strong) AVSampleBufferAudioRenderer *audio;
@property(nonatomic, strong) NSMutableDictionary<NSNumber *, ScoutStream *> *streams;
@end
@implementation ScoutPlayer
@end

// Player IDs are unique across tabs. Only layer attachment happens on the
// main queue. Keep the renderers and all samples ordered on the media queue.
static NSMutableDictionary<NSNumber *, AVSampleBufferDisplayLayer *> *displays;
static NSMutableDictionary<NSNumber *, ScoutPlayer *> *players;
static dispatch_queue_t mediaQueue(void) {
    static dispatch_once_t once;
    static dispatch_queue_t queue;
    dispatch_once(&once, ^{
        queue = dispatch_queue_create("scout.media", DISPATCH_QUEUE_SERIAL);
        players = [NSMutableDictionary new];
    });
    return queue;
}

CALayer *videoLayer(int64_t player, int fit) {
    AVSampleBufferDisplayLayer *layer = displays[@(player)];
    layer.videoGravity = fit == 1 ? AVLayerVideoGravityResizeAspectFill :
                         fit == 2 ? AVLayerVideoGravityResize : AVLayerVideoGravityResizeAspect;
    return layer;
}

void openPlayer(int64_t player, int video, int audio) {
    @autoreleasepool {
        AVSampleBufferDisplayLayer *layer = nil;
        if (video) {
            // No run loop on the Go worker. Commit the layer before the
            // first frame containing this player is sent to the window.
            [CATransaction begin];
            layer = [AVSampleBufferDisplayLayer layer];
            [CATransaction commit];
            dispatch_async(dispatch_get_main_queue(), ^{
                if (!displays) displays = [NSMutableDictionary new];
                displays[@(player)] = layer;
            });
        }
        dispatch_async(mediaQueue(), ^{
            ScoutPlayer *p = [ScoutPlayer new];
            p.streams = [NSMutableDictionary new];
            p.clock = [AVSampleBufferRenderSynchronizer new];
            p.video = layer.sampleBufferRenderer;
            if (video) [p.clock addRenderer:p.video];
            if (audio) {
                p.audio = [AVSampleBufferAudioRenderer new];
                [p.clock addRenderer:p.audio];
            }
            players[@(player)] = p;
        });
    }
}

// A WebCodecs AVC configuration can omit the coded size. Use the SPS
// and PPS in the decoder configuration record to get it from Core Media.
static id avcFormat(NSData *config) {
    const uint8_t *data = config.bytes;
    size_t size = config.length;
    if (size < 7 || data[0] != 1) return nil;
    int prefix = (data[4] & 3) + 1;
    const uint8_t *sets[2];
    size_t lengths[2], offset = 5;
    for (int kind=0; kind<2; kind++) {
        if (offset >= size) return nil;
        int count = data[offset++] & (kind ? 255 : 31);
        if (!count) return nil;
        for (int i=0; i<count; i++) {
            if (size - offset < 2) return nil;
            size_t n = data[offset] * 256 + data[offset + 1];
            offset += 2;
            if (!n || n > size - offset) return nil;
            if (!i) { sets[kind] = data + offset; lengths[kind] = n; }
            offset += n;
        }
    }
    CMVideoFormatDescriptionRef format = NULL;
    CMVideoFormatDescriptionCreateFromH264ParameterSets(NULL, 2, sets, lengths, prefix, &format);
    return CFBridgingRelease(format);
}

id videoDescription(ScoutTrack t, NSString *codec, NSData *config) {
    if (!config.length) return nil;
    if (t.width < 1 || t.height < 1) return [codec hasPrefix:@"avc"] ? avcFormat(config) : nil;
    CMVideoCodecType type;
    NSString *atom;
    if ([codec hasPrefix:@"avc1"] || [codec hasPrefix:@"avc3"]) {
        type = kCMVideoCodecType_H264;
        atom = @"avcC";
    } else if ([codec hasPrefix:@"hvc1"] || [codec hasPrefix:@"hev1"]) {
        type = kCMVideoCodecType_HEVC;
        atom = @"hvcC";
    } else if ([codec hasPrefix:@"av01"]) {
        type = kCMVideoCodecType_AV1;
        atom = @"av1C";
    } else if ([codec hasPrefix:@"vp09"]) {
        type = kCMVideoCodecType_VP9;
        atom = @"vpcC";
    } else return nil;
    NSDictionary *ext = @{(__bridge NSString *)kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms:
                            @{atom: config}};
    CMVideoFormatDescriptionRef format = NULL;
    CMVideoFormatDescriptionCreate(NULL, type, t.width, t.height, (__bridge CFDictionaryRef)ext, &format);
    return CFBridgingRelease(format);
}

id audioDescription(ScoutTrack t, NSString *codec, NSData *config) {
    AudioStreamBasicDescription desc = {0};
    desc.mSampleRate = t.sampleRate > 0 ? t.sampleRate : 44100;
    desc.mChannelsPerFrame = MAX(t.channels, 1);
    if ([codec isEqualToString:@"opus"]) {
        desc.mFormatID = kAudioFormatOpus;
        desc.mSampleRate = 48000;
        desc.mFramesPerPacket = 960;
    } else if ([codec isEqualToString:@"mp3"] || [codec isEqualToString:@"mp4a.69"] || [codec isEqualToString:@"mp4a.6b"]) {
        desc.mFormatID = kAudioFormatMPEGLayer3;
        desc.mFramesPerPacket = desc.mSampleRate < 32000 ? 576 : 1152;
        config = nil;
    } else if ([codec hasPrefix:@"mp4a.40."]) {
        desc.mFormatID = [codec isEqualToString:@"mp4a.40.5"] ? kAudioFormatMPEG4AAC_HE :
                         [codec isEqualToString:@"mp4a.40.29"] ? kAudioFormatMPEG4AAC_HE_V2 : kAudioFormatMPEG4AAC;
        desc.mFramesPerPacket = desc.mFormatID == kAudioFormatMPEG4AAC ? 1024 : 2048;
    } else return nil;
    CMAudioFormatDescriptionRef format = NULL;
    CMAudioFormatDescriptionCreate(NULL, &desc, 0, NULL, config.length, config.bytes, NULL, &format);
    return CFBridgingRelease(format);
}

void setTrack(int64_t player, int index, ScoutTrack track, const char *codec, const uint8_t *config, size_t length) {
    @autoreleasepool {
        NSString *name = [NSString stringWithUTF8String:codec].lowercaseString;
        NSData *extra = [NSData dataWithBytes:config length:length];
        dispatch_async(mediaQueue(), ^{
            ScoutPlayer *p = players[@(player)];
            if (!p) return;
            ScoutStream *s = [ScoutStream new];
            s.scale = (int32_t)MIN(MAX(track.scale, 1), INT32_MAX);
            s.format = videoDescription(track, name, extra);
            if (s.format) {
                s.renderer = p.video;
            } else {
                s.format = audioDescription(track, name, extra);
                s.renderer = p.audio;
            }
            p.streams[@(index)] = s;
        });
    }
}

static void render(ScoutStream *s, CMBlockBufferRef data, ScoutSample sample, BOOL video) {
    if (!s.format || !s.renderer) return;
    // iOS can suspend a decoder while the app is in the background.
    // Restart video only at a sync sample after that interruption.
    if (video) {
        AVSampleBufferVideoRenderer *r = (AVSampleBufferVideoRenderer *)s.renderer;
        if (r.requiresFlushToResumeDecoding || r.status == AVQueuedSampleBufferRenderingStatusFailed) {
            if (!sample.sync) return;
            [r flush];
        }
    } else if (((AVSampleBufferAudioRenderer *)s.renderer).status == AVQueuedSampleBufferRenderingStatusFailed) {
        [s.renderer flush];
    }
    CMSampleTimingInfo timing = {CMTimeMake(sample.duration, s.scale), CMTimeMake(sample.pts, s.scale),
                                 CMTimeMake(sample.dts, s.scale)};
    size_t length = CMBlockBufferGetDataLength(data);
    CMSampleBufferRef b = NULL;
    if (CMSampleBufferCreateReady(NULL, data, (__bridge CMFormatDescriptionRef)s.format,
                                  1, 1, &timing, 1, &length, &b) != noErr) return;
    if (video && (!sample.sync || sample.preroll)) {
        CFArrayRef records = CMSampleBufferGetSampleAttachmentsArray(b, true);
        if (records && CFArrayGetCount(records)) {
            CFMutableDictionaryRef a = (CFMutableDictionaryRef)CFArrayGetValueAtIndex(records, 0);
            if (!sample.sync) CFDictionarySetValue(a, kCMSampleAttachmentKey_NotSync, kCFBooleanTrue);
            if (sample.preroll) CFDictionarySetValue(a, kCMSampleAttachmentKey_DoNotDisplay, kCFBooleanTrue);
        }
    } else if (!video && sample.preroll) {
        CFDictionaryRef trim = CMTimeCopyAsDictionary(timing.duration, NULL);
        CMSetAttachment(b, kCMSampleBufferAttachmentKey_TrimDurationAtStart, trim, kCMAttachmentMode_ShouldNotPropagate);
        CFRelease(trim);
    }
    // Scout supplies at most three seconds ahead of playback.
    [s.renderer enqueueSampleBuffer:b];
    CFRelease(b);
}

void playSample(int64_t player, int index, ScoutSample sample, const uint8_t *bytes, size_t length) {
    // bytes belong to the caller until this call returns.
    CMBlockBufferRef data = NULL;
    if (CMBlockBufferCreateWithMemoryBlock(NULL, NULL, length, NULL, NULL, 0, length,
                                           kCMBlockBufferAssureMemoryNowFlag, &data) != noErr) return;
    if (CMBlockBufferReplaceDataBytes(bytes, data, 0, length) != noErr) {
        CFRelease(data);
        return;
    }
    dispatch_async(mediaQueue(), ^{
        ScoutPlayer *p = players[@(player)];
        ScoutStream *s = p.streams[@(index)];
        render(s, data, sample, s.renderer == p.video);
        CFRelease(data);
    });
}

void flushPlayer(int64_t player) {
    dispatch_async(mediaQueue(), ^{
        ScoutPlayer *p = players[@(player)];
        [p.video flush];
        [p.audio flush];
    });
}

void controlPlayer(int64_t player, double time, double rate, double volume, int muted) {
    dispatch_async(mediaQueue(), ^{
        ScoutPlayer *p = players[@(player)];
        if (!p) return;
        p.audio.muted = muted;
        p.audio.volume = volume;
        double now = CMTimeGetSeconds(p.clock.currentTime);
        if (rate != p.clock.rate || !rate || !isfinite(now) || fabs(now - time) > 0.1) {
            [p.clock setRate:rate time:CMTimeMakeWithSeconds(time, 90000)];
        }
    });
}

void closePlayer(int64_t player) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [displays[@(player)] removeFromSuperlayer];
        [displays removeObjectForKey:@(player)];
    });
    dispatch_async(mediaQueue(), ^{
        ScoutPlayer *p = players[@(player)];
        [players removeObjectForKey:@(player)];
        [p.clock setRate:0 time:kCMTimeZero];
        for (id<AVQueuedSampleBufferRendering> r in p.clock.renderers) {
            [r flush];
            [p.clock removeRenderer:r atTime:kCMTimeZero completionHandler:nil];
        }
    });
}
