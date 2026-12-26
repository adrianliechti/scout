package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

// decodeFrame reads a packet of engine.EncodeFrame, as page.js does.
func decodeFrame(t *testing.T, packet []byte) (engine.FrameHeader, []byte) {
	t.Helper()
	line, pixels, ok := bytes.Cut(packet, []byte{'\n'})
	var f engine.FrameHeader
	if !ok || json.Unmarshal(line, &f) != nil {
		t.Fatal("invalid compositor header")
	}
	return f, pixels
}

func TestDesktopMoveTiles(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	run := desktopInputs(t, b)
	run(func(c *browser.Context) {
		_, err := c.Evaluate(`(() => {
			const p = window.testPage;
			const frame = (y, reverse) => {
				const layers = [{ID:1, Kind:0, TileY:y}, {ID:2, Kind:1}];
				p.apply(new TextEncoder().encode(JSON.stringify({
					LayersChanged:true, Layers:reverse ? layers.reverse() : layers,
					UserSeq:0, X:0, Y:0, Shift:0, Scale:2, Width:240, Height:200,
					Background:{R:255,G:255,B:255,A:255}
				}) + '\n'));
			};
			frame(0);
			const doc = p.page.firstElementChild;
			const replace = p.page.replaceChildren.bind(p.page);
			let replaced = 0;
			p.page.replaceChildren = (...nodes) => { replaced++; replace(...nodes); };
			frame(-96);
			if (replaced || doc.style.transform !== 'translateY(-48px)')
				throw Error('did not move the retained layer: ' + doc.style.transform);
			frame(0, true);
			if (doc.style.transform || p.page.children[1] !== doc || p.page.lastElementChild !== p.overlay)
				throw Error('failed to restore geometry or layer order');
		})()`)
		if err != nil {
			t.Error(err)
		}
	})
}

func TestDesktopLayerPatches(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	run := desktopInputs(t, b)
	run(func(c *browser.Context) {
		_, err := c.Evaluate(`(() => {
			const p = window.testPage;
			const frame = (top, y, pixels) => {
				const line = new TextEncoder().encode(JSON.stringify({
					LayersChanged:true, Layers:[{ID:1, Kind:1}],
					Updates:[{Layer:1, X:0, Y:0, Left:0, Top:top, Size:{X:1,Y:2},
						Area:{Min:{X:0,Y:y}, Max:{X:pixels.length ? 1 : 0,Y:y+pixels.length/4}}}],
					UserSeq:0, X:0, Y:0, Shift:0, Scale:1, Width:240, Height:200,
					Background:{R:255,G:255,B:255,A:255}
				}) + '\n');
				const packet = new Uint8Array(line.length + pixels.length);
				packet.set(line);
				packet.set(pixels, line.length);
				p.apply(packet.buffer);
			};
			frame(0, 0, [255,0,0,255, 0,255,0,255]);
			const canvas = p.page.querySelector('canvas');
			frame(0, 1, [0,0,255,255]);
			frame(20, 0, []);
			const pixels = canvas.getContext('2d').getImageData(0,0,1,2).data;
			if (p.page.querySelector('canvas') !== canvas || canvas.style.top !== '20px' ||
				pixels.join() !== '255,0,0,255,0,0,255,255')
				throw Error('lost header pixels after a patch or move: ' + pixels);
		})()`)
		if err != nil {
			t.Error(err)
		}
	})
}

// WebKit can discard pending wheel input when the window writes scrollTop
// during a gesture. A sticky header like Blick's changes height on several
// successive frames, some already behind the window's scrolling.
func TestDesktopScrollAnchoring(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	run := desktopInputs(t, b)
	inputs := run(func(c *browser.Context) {
		_, err := c.Evaluate(`(() => {
			const page = window.testPage, view = page.view;
			const frame = (UserSeq, Y, Shift) => page.apply(new TextEncoder().encode(JSON.stringify({
				UserSeq, X:0, Y, Shift, PageScrolled:true, Native:true, Scale:2,
				Width:240, Height:4000+Shift, UserScrollY:true, Background:{R:255,G:255,B:255,A:255}
			}) + '\n'));
			frame(0, 0, 0);
			const follow = view.onscroll;
			view.onscroll = null; // deliver each scroll synchronously
			let next;
			window.requestAnimationFrame = fn => { next = fn; return 1; };
			window.cancelAnimationFrame = () => { next = null; };
			const paint = time => { const fn = next; next = null; fn?.(time); };
			const scroll = top => { view.scrollTop = top; follow(); };
			const writes = [], scrollTo = view.scrollTo.bind(view);
			view.scrollTo = options => { writes.push(options.top); scrollTo(options); };
			scroll(400);
			frame(1, 394, -6);
			scroll(432);
			frame(1, 384, -16); // the window is already 32px further
			scroll(464);
			frame(3, 416.25, -48); // rounding at fractional zoom
			if (writes.length || view.scrollTop !== 464 || page.scroll.y !== 416 || page.page.style.marginTop !== '48px')
				throw Error('interrupted the gesture: ' + writes);
			paint(0);
			paint(800); // a slow paint with input still queued
			if (writes.length) throw Error('treated a long paint as the end of a gesture');
			for (let time = 816; time < 1200; time += 16) paint(time);
			if (writes.join() !== '416' || view.scrollTop !== 416 || page.page.style.marginTop)
				throw Error('did not settle at the anchored position: ' + writes);
			scroll(384);
			frame(4, 432, 0); // the header expands
			scroll(352);
			frame(5, 100, 10); // the page itself also scrolled
			if (writes.join() !== '416,100' || page.page.style.marginTop)
				throw Error('lost the page scroll: ' + writes);
			scroll(60);
			frame(6, 12, -38);
			scroll(20); // reach the top before the gesture settles
			if (page.scroll.y || view.scrollTop || page.page.style.marginTop)
				throw Error('could not scroll to the top');
			frame(6, 2, -48); // a late frame while already there
			if (page.scroll.y || view.scrollTop || page.page.style.marginTop)
				throw Error('moved past the top');
		})()`)
		if err != nil {
			t.Error(err)
		}
	})
	want := [][2]float64{{400, 0}, {426, -6}, {448, -16}, {384, -48}, {400, 0}, {60, 10}, {0, -38}}
	if len(inputs) != len(want) {
		t.Fatalf("got %d scrolls, want %d", len(inputs), len(want))
	}
	for i, in := range inputs {
		if in.Type != "scroll" || in.Seq != uint64(i+1) || in.Mouse.Y != want[i][0] || in.Shift != want[i][1] {
			t.Errorf("scroll %d: got %+v, want position and shift %v", i, in, want[i])
		}
	}
}
