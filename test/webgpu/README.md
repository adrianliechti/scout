# Three.js WebGPU test and benchmark

[three.html](three.html) exercises the real Three.js `WebGPURenderer` in
Scout. It fails if Three.js falls back to WebGL, reports a GPU error or
loses its device. The test checks all three workloads before benchmarking.

- A TSL compute kernel writes 65,536 unsigned integers to a storage
  buffer. The page reads back the buffer and checks every value.
- A 400 × 300 canvas shows 63 lit, instanced boxes with depth testing,
  multisampling and an output color conversion pass. The page checks
  for both mesh colors and a change in the rendered pixels after rotation.
- A second compute pass calculates positions for 2,816 quads. The vertex
  shader reads those positions directly from the storage buffer. The
  page checks their coverage and a 12-pixel change in the first column
  when the phase advances by a quarter cycle.

## Run

From the repository root, point `SCOUT_THREE` at the `build` directory
of an existing Three.js checkout. For a reproducible run with r186, you
can instead put just the two modules in a temporary directory.

```sh
export SCOUT_THREE="$(mktemp -d)"
for file in three.webgpu.js three.core.js; do
  curl -fsSL "https://cdn.jsdelivr.net/npm/three@0.186.0/build/$file" -o "$SCOUT_THREE/$file"
done
```

Run the same workload with the default software driver and, on an
Apple silicon Mac, with Metal.

```sh
export CGO_ENABLED=0
go test -count=1 -v ./test/webgpu
go test -tags metal -count=1 -v ./test/webgpu
go test -run '^$' -bench '^BenchmarkThreeWebGPU$' -benchmem -benchtime=2s -count=3 -v ./test/webgpu
go test -tags metal -run '^$' -bench '^BenchmarkThreeWebGPU$' -benchmem -benchtime=2s -count=3 -v ./test/webgpu
```

The verbose log names the Three.js revision and the actual driver. Check
this when using `-tags metal` because the browser can fall back to software.
The three sub-benchmarks measure rendering alone (`Render`), the wave
with one compute and one render submission (`ComputeRender`), and the
integer dispatch alone (`Compute`). Each iteration waits for `queue.onSubmittedWorkDone()`. The reported time
includes JavaScript, encoding, submission and, for rendering, canvas
presentation. It excludes module loading, shader compilation, warm-up and
the initial correctness checks. `frames/s` measures unthrottled throughput,
independent of the display's refresh rate. `-benchmem` counts Go allocations.

The runner serves only the fixture and the supplied JavaScript modules on
loopback. Newer builds may also need `three.nodes.js` from the same revision.
Three.js stays outside the source tree and the Scout binary. Without
`SCOUT_THREE` or `-three /path/to/build` the comparison is skipped.
The built-in tests need no external JavaScript.

```sh
go test ./gpu/... ./webgpu/... ./webgl/...
go test ./browser -run '^Test(WebGPU|WebGL|NoGPU)'
```

## Live examples

The optional live test visits selected pages from the [WebGPU samples
gallery](https://webgpu.github.io/webgpu-samples/), [Three.js compute
particles](https://threejs.org/examples/webgpu_compute_particles.html)
and the [WebGPU Aquarium](https://greggman.github.io/webgpu-aquarium/?seed=151).
It requires internet access and no local Three.js build. The pages can
change independently of Scout.

```sh
go test -count=1 -v -run '^TestWebGPULive$' ./test/webgpu -webgpu-live
go test -tags metal -count=1 -v -run '^TestWebGPULive$/aquarium' ./test/webgpu -webgpu-live
```

The test watches canvas configuration, queue submissions, dispatches,
device loss and uncaptured GPU errors. It samples the WebGPU canvas
after submission and checks color variation. For animations it requires
two different rendered frames. It moves the pointer over the Three.js
canvas to disturb the particles. The test checks for visible output and
activity. The local fixtures provide exact pixel and buffer checks.

## wllama

The opt-in test opens the app embedded by the
[wllama Space](https://huggingface.co/spaces/ngxson/wllama). It uses the
model manager to download the [SmolLM2-135M-Instruct Q4_0
GGUF](https://huggingface.co/bartowski/SmolLM2-135M-Instruct-GGUF)
(about 92 MB) into a temporary disk profile. It then loads the model
and asks for the capital of France through the app's local chat API.
The test checks for Paris in a 20-token completion. The hardware runs
also require buffer compute dispatches during generation, counted
separately from startup. Each run downloads the model afresh.

```sh
# Apple silicon
CGO_ENABLED=0 go test -tags metal -count=1 -v -run '^TestWllama$' ./test/webgpu -wllama metal

# Linux with an NVIDIA GPU, the CUDA driver and CUDA development headers
CGO_ENABLED=1 go test -tags cuda -count=1 -v -run '^TestWllama$' ./test/webgpu -wllama cuda

# CPU comparison with WebGPU disabled
CGO_ENABLED=0 go test -count=1 -v -run '^TestWllama$' ./test/webgpu -wllama wasm
```

The CUDA build looks for `cuda.h` in `/usr/local/cuda/include` and the
compiler's include path. Set `CGO_CFLAGS=-I/path/to/include` for another
installation. Run `CGO_ENABLED=1 go test -tags cuda ./gpu ./webgpu` to
check the driver locally without downloading the model.
