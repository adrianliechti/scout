#pragma once
#include <stdint.h>
#include <stddef.h>

typedef struct {
    uint32_t scale;
    int width, height, channels;
    double sampleRate;
} ScoutTrack;

typedef struct {
    int64_t pts, dts;
    uint32_t duration;
    int sync, preroll;
} ScoutSample;

int hasVP9(void);
int hasAV1(void);
void openPlayer(int64_t player, int video, int audio);
void setTrack(int64_t player, int index, ScoutTrack track, const char *codec, const uint8_t *config, size_t length);
void playSample(int64_t player, int index, ScoutSample sample, const uint8_t *bytes, size_t length);
void flushPlayer(int64_t player);
void controlPlayer(int64_t player, double time, double rate, double volume, int muted);
void closePlayer(int64_t player);

void configureDecoder(int64_t decoder, uintptr_t output, ScoutTrack track, int video,
                      const char *codec, const uint8_t *config, size_t length);
void decodeSample(int64_t decoder, ScoutSample sample, const uint8_t *bytes, size_t length);
void flushDecoder(int64_t decoder);
void closeDecoder(int64_t decoder);

#ifdef __OBJC__
@class CALayer, NSString, NSData;
CALayer *videoLayer(int64_t player, int fit);
id videoDescription(ScoutTrack t, NSString *codec, NSData *config);
id audioDescription(ScoutTrack t, NSString *codec, NSData *config);
#endif
