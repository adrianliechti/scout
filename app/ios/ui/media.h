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

#ifdef __OBJC__
@class CALayer;
CALayer *videoLayer(int64_t player, int fit);
#endif
