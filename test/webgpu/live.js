function observeWebGPU(minColors, animated, requireCompute, movePointer) {
  if (self !== top) return;
  let ctx, scratch, prior, dispatches = 0, submissions = 0, last = 0, done = false;
  function watch(proto, name, after) {
    const original = proto[name];
    proto[name] = function(...args) {
      const result = original.apply(this, args);
      after(this, result);
      return result;
    };
  }
  watch(GPUAdapter.prototype, 'requestDevice', (_, promise) => {
    promise.then(device => {
      device.addEventListener('uncapturederror', e => scoutGPUFailed(e.error.message));
      device.lost.then(info => scoutGPUFailed('Device lost ' + info.message));
    }, e => scoutGPUFailed(String(e)));
  });
  watch(GPUCanvasContext.prototype, 'configure', context => {
    if (context.canvas instanceof HTMLCanvasElement) ctx = context;
  });
  for (const name of ['dispatchWorkgroups', 'dispatchWorkgroupsIndirect']) {
    watch(GPUComputePassEncoder.prototype, name, () => ++dispatches);
  }
  watch(GPUQueue.prototype, 'submit', () => ++submissions);

  function sample() {
    if (!ctx || !ctx.canvas.isConnected || !ctx.getConfiguration() ||
        last === submissions || (requireCompute && dispatches === 0)) return;
    last = submissions;
    if (!scratch) {
      const canvas = document.createElement('canvas');
      canvas.width = 96;
      canvas.height = 54;
      scratch = canvas.getContext('2d');
      scratch.imageSmoothingEnabled = false;
    }
    scratch.clearRect(0, 0, 96, 54);
    scratch.drawImage(ctx.canvas, 0, 0, 96, 54);
    const pixels = new Uint32Array(scratch.getImageData(0, 0, 96, 54).data.buffer);
    const colors = new Set(pixels).size;
    if (colors < minColors) return;
    if (animated && (!prior || !pixels.some((p, i) => prior[i] !== p))) {
      // The particle field rests on the ground until a pointer moves.
      if (movePointer && !prior) {
        ctx.canvas.dispatchEvent(new PointerEvent('pointermove', {
          bubbles: true, clientX: innerWidth / 2, clientY: innerHeight / 2
        }));
      }
      prior = pixels;
      return;
    }
    done = true;
    const info = ctx.getConfiguration().device.adapterInfo;
    scoutGPUReady(info.description + ', ' + colors + ' colors' +
      (animated ? ', changing pixels' : '') + ', ' + dispatches + ' dispatches');
  }
  requestAnimationFrame(function frame() {
    sample();
    if (!done) requestAnimationFrame(frame);
  });
}
