package browser

import "testing"

// Idle callbacks run once the page has nothing else to do, in the order
// they were requested; one with a timeout doesn't wait longer than that.
func TestIdleCallbacks(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = [];
const work = (ms) => { const end = performance.now() + ms; while (performance.now() < end); };
requestIdleCallback((d) => {
  const left = d.timeRemaining();
  log.push('idle ' + (left > 0 && left <= 50) + ' ' + d.didTimeout + ' ' + (d instanceof IdleDeadline));
  requestIdleCallback((e) => log.push('next period ' + (e.timeRemaining() > 0)));
  setTimeout(() => { log.push('timer'); window.last = d; }, 10);
});
requestIdleCallback(() => log.push('same period'));
requestIdleCallback((d) => log.push('timeout ' + d.didTimeout + ' ' + d.timeRemaining()), { timeout: 20 });
const canceled = requestIdleCallback(() => log.push('canceled'));
requestIdleCallback(() => log.push('canceled'), { timeout: 5 });
cancelIdleCallback(canceled);
cancelIdleCallback(canceled + 1);
let n = 0;
(function busy() { work(15); n++ < 4 ? setTimeout(busy) : log.push('done'); })()`)
	waitFor(t, p, `log.length < 6 ? '' : log.join(', ') + ', ' + last.timeRemaining()`,
		"timeout true 0, done, idle true false true, same period, timer, next period true, 0")
}

// A page that clears every timer id it can think of clears its own only,
// and its ids follow each other whatever the browser queues.
func TestTimerIDs(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body><script>
window.log = [];
onload = () => log.push('window');
const first = setTimeout(() => log.push('cleared'));
const img = document.body.appendChild(new Image());
img.onload = () => log.push('image');
img.src = URL.createObjectURL(new Blob(['<svg xmlns="http://www.w3.org/2000/svg" width="3" height="3"/>'], { type: 'image/svg+xml' }));
requestIdleCallback(() => log.push('idle'));
requestAnimationFrame(() => log.push('frame'));
const last = setTimeout(() => log.push('cleared'), 5);
for (let i = -100; i <= last + 100; i++) { clearTimeout(i); clearInterval(i); }
</script>`)
	waitFor(t, p, `log.length < 4 ? '' : log.sort().join() + ' ' + (last - first)`, "frame,idle,image,window 1")
}
