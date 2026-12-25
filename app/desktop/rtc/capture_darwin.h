#include <stdbool.h>
#include <stdint.h>

bool ScoutCaptureAuthorize(bool video);
void *ScoutCaptureStart(uintptr_t callback, bool video);
void ScoutCaptureStop(void *capture);
