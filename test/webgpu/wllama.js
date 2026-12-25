// Use the Space's custom-model dialog and its in-page chat API. The
// worker, Wasm module, GPU feature checks and shaders all come from the
// page. Nothing here imports a private, content-hashed JS bundle.
async function testWllama() {
  if (self !== top) return;
  const repo = 'bartowski/SmolLM2-135M-Instruct-GGUF';
  const file = 'SmolLM2-135M-Instruct-Q4_0.gguf';
  const url = 'https://huggingface.co/' + repo + '/resolve/main/' + file;
  const waitFor = async (label, get) => {
    const until = performance.now() + 90000;
    do {
      const found = await get();
      if (found) return found;
      await new Promise(resolve => setTimeout(resolve, 100));
    } while (performance.now() < until);
    throw Error('Timed out waiting for ' + label);
  };
  const find = (selector, text) => Array.from(document.querySelectorAll(selector))
    .find(el => !el.disabled && el.textContent.trim() === text);
  const click = async text => (await waitFor(text, () => find('button', text))).click();
  const input = (el, value) => {
    el.value = String(value);
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
  };
  const request = async (path, payload) => {
    const options = payload && {method: 'POST', body: JSON.stringify(payload),
      headers: {'Content-Type': 'application/json'}};
    const response = await fetch(new URL(path, location.href), options);
    if (!response.ok) throw Error(path + ' ' + response.status + ' ' + await response.text());
    return response.json();
  };
  const fail = e => scoutGPUFailed(String(e) + '\n' + (e.stack || ''));
  try {
    await waitFor('model manager', () => find('button', 'Add GGUF'));
    if (!document.querySelector('input[type=number]')) await click('Load parameters');
    const params = await waitFor('load parameters', () => {
      const inputs = document.querySelectorAll('input[type=number]');
      return inputs.length === 3 && Array.from(inputs);
    });
    // Threads, context and batch. Keep the small prompt in a single batch.
    params.forEach((el, i) => input(el, [1, 256, 64][i]));
    await click('Add GGUF');
    input(await waitFor('repository', () => document.getElementById('hf-repo')), repo);
    const trigger = await waitFor('GGUF list', () => {
      const el = document.getElementById('hf-file');
      return el && !el.disabled && el;
    });
    const pointer = (el, type) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'mouse', button: 0, bubbles: true, cancelable: true,
    }));
    pointer(trigger, 'pointerdown');
    pointer(await waitFor(file, () => find('[role=option]', file)), 'pointerup');
    await waitFor('selected model', () => trigger.textContent.trim() === file);
    await click('Add model');
    // Only click a download button in the row of the requested file.
    const download = await waitFor('download button', () => {
      let row = find('span,div,p', file);
      while (row) {
        const buttons = Array.from(row.querySelectorAll('button'))
          .filter(b => b.textContent.trim() === 'Download');
        if (buttons.length) return buttons.length === 1 && buttons[0];
        row = row.parentElement;
      }
    });
    download.click();
    const model = await waitFor('download', async () =>
      (await request('/v1/models')).data.find(m => m.path === url));
    const {usage} = await navigator.storage.estimate();
    if (usage < 91893088) throw Error('Model missing from OPFS, usage ' + usage);
    await request('/models/load', {model: model.id});
    window.scoutChat = async () => {
      const result = await request('/v1/chat/completions', {
        model: model.id, messages: [{role: 'user', content: 'What is the capital of France?'}],
        max_tokens: 20, temperature: 0, seed: 42, stream: false,
      });
      const text = result.choices[0].message.content;
      if (result.usage.completion_tokens !== 20 || !text.includes('Paris')) {
        throw Error('Unexpected completion ' + JSON.stringify(result));
      }
      scoutGPUReady(text);
    };
    scoutGPUReady('Loaded ' + model.id + ' with ' + usage + ' bytes in OPFS');
  } catch (e) { fail(e); }
}
