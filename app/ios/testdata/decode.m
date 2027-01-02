#import <AVFoundation/AVFoundation.h>
#import "../ui/Media.m"
#import "../ui/Decoder.m"
#include <math.h>
#include <stdio.h>

// What the decoder reported since the last flush. Its queue writes, and the
// test reads once the flush is done.
typedef struct {
    int chunks, channels, skipped;
    int64_t pts[64];
    int frames[64];
    double power[2]; // the sum of squares of each channel's last chunk
    char failed[128];
    dispatch_semaphore_t flushed;
} Output;

void ScoutPicture(uintptr_t h, int64_t pts, int width, int height, int stride, uint8_t *data) {}
void ScoutAudio(uintptr_t h, int64_t pts, double rate, int channels, int frames, float **planes) {
    Output *o = (Output *)h;
    if (rate != 48000 || o->chunks == 64) return;
    o->pts[o->chunks] = pts;
    o->frames[o->chunks++] = frames;
    o->channels = channels;
    for (int c = 0; c < MIN(channels, 2); c++) {
        o->power[c] = 0;
        for (int i = 0; i < frames; i++) o->power[c] += planes[c][i] * planes[c][i];
    }
}
void ScoutDecoderSkipped(uintptr_t h) { ((Output *)h)->skipped++; }
void ScoutDecoderFlushed(uintptr_t h) { dispatch_semaphore_signal(((Output *)h)->flushed); }
void ScoutDecoderFailed(uintptr_t h, char *reason) { strlcpy(((Output *)h)->failed, reason, sizeof ((Output *)h)->failed); }
void ScoutDecoderClosed(uintptr_t h) {}

// Packets of a 440 Hz sine, half as loud on the right.
static NSArray<NSData *> *encode(int frames, int channels, int count) {
    AudioStreamBasicDescription desc = {.mSampleRate = 48000, .mFormatID = kAudioFormatOpus,
                                        .mFramesPerPacket = frames, .mChannelsPerFrame = channels};
    AVAudioFormat *to = [[AVAudioFormat alloc] initWithStreamDescription:&desc];
    AVAudioFormat *from = [[AVAudioFormat alloc] initStandardFormatWithSampleRate:48000 channels:channels];
    AVAudioConverter *encoder = [[AVAudioConverter alloc] initFromFormat:from toFormat:to];
    NSMutableArray *packets = [NSMutableArray new];
    __block int at = 0;
    while (encoder && packets.count < count) {
        AVAudioCompressedBuffer *out = [[AVAudioCompressedBuffer alloc] initWithFormat:to packetCapacity:1
                                                                     maximumPacketSize:encoder.maximumOutputPacketSize];
        AVAudioConverterOutputStatus status = [encoder convertToBuffer:out error:nil
            withInputFromBlock:^AVAudioBuffer *(AVAudioPacketCount n, AVAudioConverterInputStatus *state) {
                AVAudioPCMBuffer *pcm = [[AVAudioPCMBuffer alloc] initWithPCMFormat:from frameCapacity:n];
                pcm.frameLength = n;
                for (int i = 0; i < n; i++, at++) {
                    float v = 0.4 * sin(2 * M_PI * 440 * at / 48000);
                    for (int c = 0; c < channels; c++) pcm.floatChannelData[c][i] = c ? v / 2 : v;
                }
                *state = AVAudioConverterInputStatus_HaveData;
                return pcm;
            }];
        if (status != AVAudioConverterOutputStatus_HaveData || !out.packetCount) return nil;
        [packets addObject:[NSData dataWithBytes:out.data length:out.packetDescriptions[0].mDataByteSize]];
    }
    return packets;
}

// One packet of several (RFC 6716, section 3.2.5: code 3, VBR).
static NSData *join(NSArray<NSData *> *packets) {
    uint8_t head[] = {((const uint8_t *)packets[0].bytes)[0] | 3, 0x80 | packets.count};
    NSMutableData *out = [NSMutableData dataWithBytes:head length:2];
    for (int i = 0; i + 1 < packets.count; i++) {
        size_t n = packets[i].length - 1;
        uint8_t size[] = {n < 252 ? n : 252 + (n & 3), (n - MIN(n, 252 + (n & 3))) / 4};
        [out appendBytes:size length:n < 252 ? 1 : 2];
    }
    for (NSData *p in packets) [out appendBytes:p.bytes + 1 length:p.length - 1];
    return out;
}

static void configure(int id, Output *o, int channels) {
    uint8_t head[] = {'O', 'p', 'u', 's', 'H', 'e', 'a', 'd', 1, channels, 0x38, 1, 0x80, 0xbb, 0, 0, 0, 0, 0};
    configureDecoder(id, (uintptr_t)o, (ScoutTrack){.scale = 1000000, .channels = channels, .sampleRate = 48000},
                     0, "opus", head, sizeof head);
}

static void flush(int id, Output *o) {
    flushDecoder(id);
    dispatch_semaphore_wait(o->flushed, DISPATCH_TIME_FOREVER);
}

// Each packet becomes audio of its length and time, also where a stream
// changes the length.
static BOOL decode(int channels) {
    static const int lengths[] = {960, 480, 120, 1920, 2880, 5760, 960};
    Output o = {.flushed = dispatch_semaphore_create(0)};
    configure(channels, &o, channels);
    for (int l = 0; l < sizeof lengths / sizeof *lengths; l++) {
        int want = lengths[l], count = 8;
        NSArray<NSData *> *packets = encode(want == 5760 ? 960 : want, channels, want == 5760 ? 6 * count : count);
        if (!packets.count) {
            fprintf(stderr, "could not encode packets of %d frames\n", want);
            return NO;
        }
        o.chunks = 0;
        for (int i = 0; i < count; i++) {
            NSData *p = want == 5760 ? join([packets subarrayWithRange:NSMakeRange(6 * i, 6)]) : packets[i];
            decodeSample(channels, (ScoutSample){.pts = i * 1000 + 7, .sync = 1}, p.bytes, p.length);
        }
        flush(channels, &o);
        if (o.chunks != count || o.channels != channels || o.skipped || o.failed[0]) {
            fprintf(stderr, "%d packets of %d frames: %d chunks of %d channels, %d skipped, %s\n",
                    count, want, o.chunks, o.channels, o.skipped, o.failed);
            return NO;
        }
        for (int i = 0; i < count; i++) {
            if (o.frames[i] != want || o.pts[i] != i * 1000 + 7) {
                fprintf(stderr, "packet %d of %d frames: %d at %lld\n", i, want, o.frames[i], o.pts[i]);
                return NO;
            }
        }
        // A fraction of a period has no steady level.
        for (int c = 0; c < channels && want >= 480; c++) {
            double rms = sqrt(o.power[c] / want), level = (c ? 0.2 : 0.4) / sqrt(2);
            if (fabs(rms - level) > level / 5) {
                fprintf(stderr, "packets of %d frames: channel %d has level %f, want %f\n", want, c, rms, level);
                return NO;
            }
        }
    }
    closeDecoder(channels);
    return YES;
}

// A codec opens in mono and stereo only, which are what canDecode accepts.
static BOOL opens(const char *codec) {
    for (int channels = 1; channels <= 8; channels++) {
        Output o = {.flushed = dispatch_semaphore_create(0)};
        configureDecoder(9, (uintptr_t)&o, (ScoutTrack){.scale = 1000000, .channels = channels, .sampleRate = 48000},
                         0, codec, NULL, 0);
        flush(9, &o);
        closeDecoder(9);
        if (!o.failed[0] != (channels <= 2)) {
            fprintf(stderr, "%s of %d channels: %s\n", codec, channels, o.failed[0] ? o.failed : "opened");
            return NO;
        }
    }
    return YES;
}

int main(void) {
    @autoreleasepool {
        return !(decode(1) && decode(2) && opens("opus") && opens("mp4a.40.2") && opens("mp3"));
    }
}
