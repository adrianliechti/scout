// The worker runs Scout. The page compiles scout.wasm, showing its
// progress, and posts the module here; Scout's main (main.go) then takes
// over onmessage and posts {"Type":"ready"}.
importScripts('wasm_exec.js');

onmessage = async e => {
  const go = new Go();
  try {
    const instance = await WebAssembly.instantiate(e.data, go.importObject);
    await go.run(instance);
    postMessage(JSON.stringify({ Type: 'exit' }));
  } catch (err) {
    postMessage(JSON.stringify({ Type: 'exit', Data: String(err) }));
  }
};
