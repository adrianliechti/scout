#import "capture_darwin.h"

#import <AudioToolbox/AudioToolbox.h>
#import <AVFoundation/AVFoundation.h>
#import <VideoToolbox/VideoToolbox.h>
#include <string.h>

extern void scoutCaptureDevice(uintptr_t callback, const char *deviceID, const char *label);
extern void scoutCapturePCM(uintptr_t callback, const void *data, int size);
extern void scoutCaptureFrame(uintptr_t callback, void *data, int size, void *config, int configSize,
                              int width, int height, int64_t pts, uint32_t duration, bool sync);

enum { AudioRate = 48000, AudioFrames = 960, VideoRate = 90000 };

typedef struct {
    int16_t samples[AudioFrames];
    UInt32 filled;
    UInt32 read;
    uint64_t timestamp;
    AudioConverterRef encoder;
} ScoutAudio;

@interface ScoutCapture : NSObject <AVCaptureVideoDataOutputSampleBufferDelegate, AVCaptureAudioDataOutputSampleBufferDelegate> {
@public
    uintptr_t callback;
    VTCompressionSessionRef videoEncoder;
    ScoutAudio audio;
}
@property(nonatomic, strong) AVCaptureSession *session;
@property(nonatomic, strong) AVCaptureOutput *output;
@property(nonatomic, strong) dispatch_queue_t queue;
@end

static OSStatus ReadPCM(AudioConverterRef converter, UInt32 *packets, AudioBufferList *data,
                        AudioStreamPacketDescription **description, void *ref) {
    (void)converter;
    ScoutAudio *audio = ref;
    *packets = MIN(*packets, audio->filled - audio->read);
    data->mNumberBuffers = 1;
    data->mBuffers[0] = (AudioBuffer){1, *packets * sizeof(int16_t), audio->samples + audio->read};
    audio->read += *packets;
    if (description) *description = NULL;
    return noErr;
}

static bool SetupOpus(ScoutAudio *audio, const AudioStreamBasicDescription *pcm) {
    AudioStreamBasicDescription opus = {
        .mSampleRate = AudioRate,
        .mFormatID = kAudioFormatOpus,
        .mFramesPerPacket = AudioFrames,
        .mChannelsPerFrame = 1,
    };
    if (AudioConverterNew(pcm, &opus, &audio->encoder) != noErr) return false;
    UInt32 bitrate = 32000;
    AudioConverterSetProperty(audio->encoder, kAudioConverterEncodeBitRate, sizeof(bitrate), &bitrate);
    return true;
}

static void AppendPCM(ScoutCapture *capture, const int16_t *input, UInt32 frames) {
    ScoutAudio *audio = &capture->audio;
    while (frames) {
        UInt32 n = MIN(frames, AudioFrames - audio->filled);
        memcpy(audio->samples + audio->filled, input, n * sizeof(*input));
        audio->filled += n;
        input += n;
        frames -= n;
        if (audio->filled != AudioFrames) continue;

        scoutCapturePCM(capture->callback, audio->samples, sizeof(audio->samples));
        uint8_t encoded[4096];
        AudioBufferList output = {1, {{1, sizeof(encoded), encoded}}};
        AudioStreamPacketDescription packet = {0};
        UInt32 packets = 1;
        audio->read = 0;
        OSStatus status = AudioConverterFillComplexBuffer(audio->encoder, ReadPCM, audio, &packets, &output, &packet);
        if (status == noErr && packets && packet.mDataByteSize && packet.mStartOffset >= 0 &&
            packet.mDataByteSize <= sizeof(encoded) && packet.mStartOffset <= sizeof(encoded) - packet.mDataByteSize) {
            scoutCaptureFrame(capture->callback, encoded + packet.mStartOffset, packet.mDataByteSize,
                              NULL, 0, 0, 0, audio->timestamp, AudioFrames, true);
            audio->timestamp += AudioFrames;
        }
        audio->filled = 0;
    }
}

static void EncodedVideo(void *ref, void *frame, OSStatus status, VTEncodeInfoFlags flags, CMSampleBufferRef buffer) {
    (void)frame;
    (void)flags;
    if (status != noErr || !buffer || !CMSampleBufferDataIsReady(buffer)) return;
    @autoreleasepool {
        ScoutCapture *capture = (__bridge ScoutCapture *)ref;
        CMFormatDescriptionRef format = CMSampleBufferGetFormatDescription(buffer);
        CMVideoDimensions dimensions = CMVideoFormatDescriptionGetDimensions(format);
        NSDictionary *atoms = (__bridge NSDictionary *)CMFormatDescriptionGetExtension(format, kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms);
        NSData *configuration = atoms[@"avcC"];
        if (!configuration.length) return;

        CMBlockBufferRef block = CMSampleBufferGetDataBuffer(buffer);
        size_t size = block ? CMBlockBufferGetDataLength(block) : 0;
        if (!size || size > INT32_MAX) return;
        NSMutableData *bytes = [NSMutableData dataWithLength:size];
        if (CMBlockBufferCopyDataBytes(block, 0, size, bytes.mutableBytes) != kCMBlockBufferNoErr) return;

        NSArray *attachments = (__bridge NSArray *)CMSampleBufferGetSampleAttachmentsArray(buffer, false);
        bool sync = ![attachments.firstObject[(__bridge NSString *)kCMSampleAttachmentKey_NotSync] boolValue];
        CMTime ptsTime = CMSampleBufferGetPresentationTimeStamp(buffer);
        CMTime durTime = CMSampleBufferGetDuration(buffer);
        if (!CMTIME_IS_NUMERIC(ptsTime)) return;
        int64_t pts = CMTimeConvertScale(ptsTime, VideoRate, kCMTimeRoundingMethod_Default).value;
        int64_t duration = CMTIME_IS_NUMERIC(durTime) ? CMTimeConvertScale(durTime, VideoRate, kCMTimeRoundingMethod_Default).value : 0;
        scoutCaptureFrame(capture->callback, bytes.mutableBytes, (int)size,
                          (void *)configuration.bytes, (int)configuration.length, dimensions.width, dimensions.height,
                          pts, duration > 0 && duration <= UINT32_MAX ? (uint32_t)duration : VideoRate / 30, sync);
    }
}

static bool SetupVideo(ScoutCapture *capture, CVPixelBufferRef buffer) {
    // Some cameras still deliver 1080p with the 720p session preset.
    // Let VideoToolbox scale to fit H.264 Baseline level 3.1 at 30 fps,
    // preserving the aspect ratio and even dimensions for 4:2:0.
    size_t w = CVPixelBufferGetWidth(buffer), h = CVPixelBufferGetHeight(buffer);
    if (!w || !h) return false;
    double scale = MIN(1.0, MIN(1280.0 / w, 720.0 / h));
    int width = (int)(w * scale) & ~1, height = (int)(h * scale) & ~1;
    VTCompressionSessionRef encoder = NULL;
    OSStatus error = VTCompressionSessionCreate(NULL, width, height, kCMVideoCodecType_H264, NULL, NULL, NULL,
                                                EncodedVideo, (__bridge void *)capture, &encoder);
    if (error != noErr) return false;
    NSDictionary *properties = @{
        (__bridge NSString *)kVTCompressionPropertyKey_RealTime: @YES,
        (__bridge NSString *)kVTCompressionPropertyKey_ProfileLevel: (__bridge NSString *)kVTProfileLevel_H264_Baseline_3_1,
        (__bridge NSString *)kVTCompressionPropertyKey_AllowFrameReordering: @NO,
        (__bridge NSString *)kVTCompressionPropertyKey_ExpectedFrameRate: @30,
        (__bridge NSString *)kVTCompressionPropertyKey_AverageBitRate: @1000000,
        (__bridge NSString *)kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration: @1,
    };
    if (VTSessionSetProperties(encoder, (__bridge CFDictionaryRef)properties) != noErr ||
        VTCompressionSessionPrepareToEncodeFrames(encoder) != noErr) {
        VTCompressionSessionInvalidate(encoder);
        CFRelease(encoder);
        return false;
    }
    capture->videoEncoder = encoder;
    return true;
}

@implementation ScoutCapture
- (void)captureOutput:(AVCaptureOutput *)output didOutputSampleBuffer:(CMSampleBufferRef)buffer fromConnection:(AVCaptureConnection *)connection {
    (void)connection;
    if ([output isKindOfClass:[AVCaptureVideoDataOutput class]]) {
        CVPixelBufferRef pixels = CMSampleBufferGetImageBuffer(buffer);
        if (!pixels || (!videoEncoder && !SetupVideo(self, pixels))) return;
        CMTime pts = CMSampleBufferGetPresentationTimeStamp(buffer);
        CMTime duration = CMSampleBufferGetDuration(buffer);
        VTCompressionSessionEncodeFrame(videoEncoder, pixels, pts, duration, NULL, NULL, NULL);
        return;
    }

    CMFormatDescriptionRef format = CMSampleBufferGetFormatDescription(buffer);
    const AudioStreamBasicDescription *pcm = CMAudioFormatDescriptionGetStreamBasicDescription(format);
    if (!pcm || pcm->mFormatID != kAudioFormatLinearPCM || pcm->mSampleRate != AudioRate || pcm->mChannelsPerFrame != 1 ||
        pcm->mBitsPerChannel != 16 || pcm->mBytesPerFrame != sizeof(int16_t)) return;
    if (!audio.encoder && !SetupOpus(&audio, pcm)) return;

    AudioBufferList list = {0};
    CMBlockBufferRef block = NULL;
    OSStatus status = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(buffer, NULL, &list, sizeof(list),
                                                                            NULL, NULL, 0, &block);
    if (status == noErr && list.mNumberBuffers == 1 && list.mBuffers[0].mData) {
        AppendPCM(self, list.mBuffers[0].mData, list.mBuffers[0].mDataByteSize / sizeof(int16_t));
    }
    if (block) CFRelease(block);
}
@end

bool ScoutCaptureAuthorize(bool video) {
    @autoreleasepool {
        AVMediaType type = video ? AVMediaTypeVideo : AVMediaTypeAudio;
        AVAuthorizationStatus status = [AVCaptureDevice authorizationStatusForMediaType:type];
        if (status != AVAuthorizationStatusNotDetermined) return status == AVAuthorizationStatusAuthorized;
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        __block BOOL allowed = NO;
        [AVCaptureDevice requestAccessForMediaType:type completionHandler:^(BOOL granted) {
            allowed = granted;
            dispatch_semaphore_signal(done);
        }];
        dispatch_semaphore_wait(done, DISPATCH_TIME_FOREVER);
        return allowed;
    }
}

// Prefer the current system default and include external cameras, virtual
// inputs and Continuity devices. Discovery never starts a capture session.
static NSArray<AVCaptureDevice *> *CaptureDevices(bool video) {
    AVMediaType type = video ? AVMediaTypeVideo : AVMediaTypeAudio;
    NSArray *types = video ? @[AVCaptureDeviceTypeBuiltInWideAngleCamera, AVCaptureDeviceTypeExternal,
                               AVCaptureDeviceTypeContinuityCamera, AVCaptureDeviceTypeDeskViewCamera]
                           : @[AVCaptureDeviceTypeMicrophone, AVCaptureDeviceTypeExternal];
    AVCaptureDeviceDiscoverySession *discovery = [AVCaptureDeviceDiscoverySession
        discoverySessionWithDeviceTypes:types mediaType:type position:AVCaptureDevicePositionUnspecified];
    NSMutableArray *devices = [NSMutableArray array];
    AVCaptureDevice *preferred = [AVCaptureDevice defaultDeviceWithMediaType:type];
    if (preferred) [devices addObject:preferred];
    for (AVCaptureDevice *device in discovery.devices) {
        if (![device.uniqueID isEqualToString:preferred.uniqueID]) [devices addObject:device];
    }
    return devices;
}

void ScoutCaptureDevices(uintptr_t callback, bool video) {
    @autoreleasepool {
        for (AVCaptureDevice *device in CaptureDevices(video)) {
            scoutCaptureDevice(callback, device.uniqueID.UTF8String, device.localizedName.UTF8String);
        }
    }
}

void *ScoutCaptureStart(uintptr_t callback, bool video, const char *deviceID) {
    @autoreleasepool {
        NSString *wanted = [NSString stringWithUTF8String:deviceID];
        AVCaptureDevice *device = nil;
        for (AVCaptureDevice *candidate in CaptureDevices(video)) {
            if (!wanted.length || [candidate.uniqueID isEqualToString:wanted]) {
                device = candidate;
                break;
            }
        }
        if (!device) return NULL;
        NSError *error = nil;
        AVCaptureDeviceInput *input = [AVCaptureDeviceInput deviceInputWithDevice:device error:&error];
        if (!input) return NULL;

        ScoutCapture *capture = [ScoutCapture new];
        capture->callback = callback;
        capture.queue = dispatch_queue_create("scout.capture", DISPATCH_QUEUE_SERIAL);
        capture.session = [AVCaptureSession new];
        [capture.session beginConfiguration];
        if (![capture.session canAddInput:input]) return NULL;
        [capture.session addInput:input];
        if (video) {
            if ([capture.session canSetSessionPreset:AVCaptureSessionPreset1280x720]) {
                capture.session.sessionPreset = AVCaptureSessionPreset1280x720;
            }
            AVCaptureVideoDataOutput *output = [AVCaptureVideoDataOutput new];
            output.videoSettings = @{(NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange)};
            output.alwaysDiscardsLateVideoFrames = YES;
            [output setSampleBufferDelegate:capture queue:capture.queue];
            capture.output = output;
        } else {
            AVCaptureAudioDataOutput *output = [AVCaptureAudioDataOutput new];
            output.audioSettings = @{
                AVFormatIDKey: @(kAudioFormatLinearPCM), AVSampleRateKey: @(AudioRate), AVNumberOfChannelsKey: @1,
                AVLinearPCMBitDepthKey: @16, AVLinearPCMIsFloatKey: @NO, AVLinearPCMIsBigEndianKey: @NO,
                AVLinearPCMIsNonInterleavedKey: @NO,
            };
            [output setSampleBufferDelegate:capture queue:capture.queue];
            capture.output = output;
        }
        if (![capture.session canAddOutput:capture.output]) return NULL;
        [capture.session addOutput:capture.output];
        [capture.session commitConfiguration];
        [capture.session startRunning];
        if (!capture.session.isRunning) return NULL;
        return (__bridge_retained void *)capture;
    }
}

void ScoutCaptureStop(void *ptr) {
    @autoreleasepool {
        ScoutCapture *capture = (__bridge_transfer ScoutCapture *)ptr;
        [capture.session stopRunning];
        if ([capture.output isKindOfClass:[AVCaptureVideoDataOutput class]]) {
            [(AVCaptureVideoDataOutput *)capture.output setSampleBufferDelegate:nil queue:NULL];
        } else {
            [(AVCaptureAudioDataOutput *)capture.output setSampleBufferDelegate:nil queue:NULL];
        }
        dispatch_sync(capture.queue, ^{
            if (capture->videoEncoder) {
                VTCompressionSessionCompleteFrames(capture->videoEncoder, kCMTimeInvalid);
                VTCompressionSessionInvalidate(capture->videoEncoder);
                CFRelease(capture->videoEncoder);
            }
            if (capture->audio.encoder) AudioConverterDispose(capture->audio.encoder);
        });
    }
}
