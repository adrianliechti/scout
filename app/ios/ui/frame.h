#pragma once
#include <stdint.h>

// Only values cross the language boundary. Pixels are borrowed for one call.
typedef struct {
    double width, height, scale, x, y, shift;
    uint64_t seq;
    int reset, layersChanged, scrollersChanged, userX, userY, pageScrolled, canceled, fullscreen;
    unsigned char red, green, blue, alpha;
} ScoutMetrics;

typedef struct {
    double pos, size, start, length, viewport, before, after;
} ScoutAxis;

typedef struct {
    int64_t player;
    int show, fit;
    double x, y, width, height, clipX, clipY, clipWidth, clipHeight;
} ScoutVideo;

typedef struct {
    int id, fixed, sticky;
    double tileY;
    ScoutAxis horizontal, vertical;
    ScoutVideo video;
} ScoutGroup;

typedef struct {
    int fixed, x, y;
    double left, top, width, height, offsetX, offsetY, maxX, maxY;
} ScoutRegion;

// No pixels drop the tile, or with column -1 all that the layer has.
typedef struct {
    int layer, column, row;
    double x, y, width, height;
} ScoutTile;

void *beginFrame(ScoutMetrics metrics);
void addGroup(void *frame, ScoutGroup group);
void addRegion(void *frame, ScoutRegion region);
void updateTile(void *frame, ScoutTile tile, const unsigned char *pixels, int width, int height, int stride);
void endFrame(void *frame, uintptr_t session);
