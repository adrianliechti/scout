#import "../capture_darwin.m"
#include <stdio.h>

void scoutCaptureDevice(uintptr_t callback, const char *deviceID, const char *label) {}
typedef struct { int levels, packets; } AudioCheck;
void scoutCapturePCM(uintptr_t callback, const void *data, int size) {
    if (size == AudioFrames * sizeof(int16_t) && ((const int16_t *)data)[0] == 8000) {
        ((AudioCheck *)callback)->levels++;
    }
}

// The callback runs before VTCompressionSessionCompleteFrames returns.
void scoutCaptureFrame(uintptr_t callback, void *data, int size, void *config, int configSize,
                       int width, int height, int64_t pts, uint32_t duration, bool sync) {
    if (!width && !height) {
        AudioCheck *check = (AudioCheck *)callback;
        if (data && size > 0 && duration == AudioFrames && pts == check->packets * AudioFrames) {
            check->packets++;
        }
    } else if (data && size && config && configSize && sync) {
        *(CMVideoDimensions *)callback = (CMVideoDimensions){width, height};
    }
}

static bool encodeAudio(void) {
    AudioStreamBasicDescription input = {
        .mSampleRate = AudioRate, .mFormatID = kAudioFormatLinearPCM,
        .mFormatFlags = kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked,
        .mBytesPerPacket = 2, .mFramesPerPacket = 1, .mBytesPerFrame = 2,
        .mChannelsPerFrame = 1, .mBitsPerChannel = 16,
    };
    AudioCheck check = {0};
    ScoutCapture *capture = [ScoutCapture new];
    capture->callback = (uintptr_t)&check;
    if (!SetupOpus(&capture->audio, &input)) return false;
    int16_t samples[AudioFrames];
    for (int i = 0; i < AudioFrames; ++i) samples[i] = (i % 96 < 48) ? 8000 : -8000;
    for (int i = 0; i < 50; ++i) {
        AppendPCM(capture, samples, 400);
        AppendPCM(capture, samples + 400, AudioFrames - 400);
    }
    AudioConverterDispose(capture->audio.encoder);
    if (check.levels == 50 && check.packets >= 48) return true;
    fprintf(stderr, "expected 1s of PCM and Opus, received %d PCM buffers and %d packets\n", check.levels, check.packets);
    return false;
}

static bool encode(int width, int height, int outWidth, int outHeight) {
    CVPixelBufferRef pixels = NULL;
    NSDictionary *attrs = @{(NSString *)kCVPixelBufferIOSurfacePropertiesKey: @{}};
    CVReturn err = CVPixelBufferCreate(NULL, width, height, kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
                                       (__bridge CFDictionaryRef)attrs, &pixels);
    if (err != kCVReturnSuccess) return false;
    CVPixelBufferLockBaseAddress(pixels, 0);
    for (size_t plane = 0; plane < 2; plane++) {
        memset(CVPixelBufferGetBaseAddressOfPlane(pixels, plane), plane ? 128 : 16,
               CVPixelBufferGetBytesPerRowOfPlane(pixels, plane) * CVPixelBufferGetHeightOfPlane(pixels, plane));
    }
    CVPixelBufferUnlockBaseAddress(pixels, 0);

    CMVideoDimensions actual = {0};
    ScoutCapture *capture = [ScoutCapture new];
    capture->callback = (uintptr_t)&actual;
    if (SetupVideo(capture, pixels)) {
        VTCompressionSessionEncodeFrame(capture->videoEncoder, pixels, kCMTimeZero, CMTimeMake(1, 30), NULL, NULL, NULL);
        VTCompressionSessionCompleteFrames(capture->videoEncoder, kCMTimeInvalid);
        VTCompressionSessionInvalidate(capture->videoEncoder);
        CFRelease(capture->videoEncoder);
    }
    CVPixelBufferRelease(pixels);
    if (actual.width == outWidth && actual.height == outHeight) return true;
    fprintf(stderr, "%dx%d produced %dx%d, expected %dx%d\n", width, height,
            actual.width, actual.height, outWidth, outHeight);
    return false;
}

int main(void) {
    @autoreleasepool {
        return !(encodeAudio() && encode(1920, 1080, 1280, 720) && encode(1600, 1200, 960, 720) && encode(640, 480, 640, 480));
    }
}
