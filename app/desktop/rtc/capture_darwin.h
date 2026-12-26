#include <stdbool.h>
#include <stdint.h>

bool ScoutCaptureAuthorize(bool video);
void ScoutCaptureDevices(uintptr_t callback, bool video);
void *ScoutCaptureStart(uintptr_t callback, bool video, const char *deviceID);
void ScoutCaptureStop(void *capture);
