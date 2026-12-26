#import "../capture_darwin.m"
#include <stdio.h>

// The callback runs before VTCompressionSessionCompleteFrames returns.
void scoutCaptureFrame(uintptr_t callback, void *data, int size, void *config, int configSize,
                       int width, int height, int64_t pts, uint32_t duration, bool sync) {
    if (data && size && config && configSize && sync) {
        *(CMVideoDimensions *)callback = (CMVideoDimensions){width, height};
    }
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
        return !(encode(1920, 1080, 1280, 720) && encode(1600, 1200, 960, 720) && encode(640, 480, 640, 480));
    }
}
