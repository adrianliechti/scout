// The Go callbacks of ../codec_ios.go, which decode.m stands in for.
#pragma once
#include <stdint.h>

void ScoutPicture(uintptr_t h, int64_t pts, int width, int height, int stride, uint8_t *data);
void ScoutAudio(uintptr_t h, int64_t pts, double rate, int channels, int frames, float **planes);
void ScoutDecoderSkipped(uintptr_t h);
void ScoutDecoderFlushed(uintptr_t h);
void ScoutDecoderFailed(uintptr_t h, char *reason);
void ScoutDecoderClosed(uintptr_t h);
