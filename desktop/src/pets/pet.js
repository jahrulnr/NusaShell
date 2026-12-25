'use strict';

// The pet page: plays the pose main sends, reports the outline the window
// is cut to, and tells a click from a drag. It decides nothing else.
(() => {
  const host = window.petHost;
  const canvas = document.getElementById('pet');
  const bubble = document.getElementById('bubble');
  const context = canvas.getContext('2d');

  // The outline is cut in bands this tall, from pixels more opaque than this.
  const BAND = 4;
  const ALPHA = 8;
  const DRAG_PX = 4;
  const DOUBLE_CLICK_MS = 250;
  const BUBBLE_MARGIN = 8;

  let outfit = null; // {image, animations, cell, gazeRow, outlines}
  let pose = { animation: 'idle', heading: -1, title: '', detail: '' };
  let playing = '';
  let frameTimer = null;

  // outline covers every frame of one animation, so the window's edge stays
  // put while it plays and changes only when the pose does.
  function outline(name, cells) {
    const known = outfit.outlines.get(name);
    if (known) return known;
    const { width, height } = outfit.cell;
    const sheet = new OffscreenCanvas(width, height).getContext('2d', { willReadFrequently: true });
    for (const [column, row] of cells) {
      sheet.drawImage(outfit.image, column * width, row * height, width, height, 0, 0, width, height);
    }
    const { data } = sheet.getImageData(0, 0, width, height);
    const rects = [];
    for (let y = 0; y < height; y += BAND) {
      let start = -1;
      for (let x = 0; x <= width; x += 1) {
        let solid = false;
        for (let line = y; x < width && line < y + BAND && !solid; line += 1) {
          solid = data[(line * width + x) * 4 + 3] > ALPHA;
        }
        if (solid && start < 0) start = x;
        if (!solid && start >= 0) {
          rects.push({ x: start, y, width: x - start, height: BAND });
          start = -1;
        }
      }
    }
    outfit.outlines.set(name, rects);
    return rects;
  }

  function draw([column, row]) {
    const { width, height } = outfit.cell;
    context.clearRect(0, 0, width, height);
    context.drawImage(outfit.image, column * width, row * height, width, height, 0, 0, width, height);
  }

  function render() {
    bubble.hidden = !pose.title;
    document.getElementById('title').textContent = pose.title;
    document.getElementById('detail').textContent = pose.detail;
    if (!outfit) return;

    const gazing = pose.heading >= 0;
    const { row, delays, loop } = outfit.animations[pose.animation];
    const gazeCells = Array.from({ length: 16 }, (_, i) => [i % 8, outfit.gazeRow + Math.floor(i / 8)]);
    const cells = gazing ? gazeCells : delays.map((_, column) => [column, row]);

    const rects = outline(gazing ? 'gaze' : pose.animation, cells)
      .map((rect) => ({ ...rect, x: rect.x + canvas.offsetLeft, y: rect.y + canvas.offsetTop }));
    if (pose.title) {
      const box = bubble.getBoundingClientRect();
      rects.push({
        x: Math.floor(box.left), y: Math.floor(box.top),
        width: Math.ceil(box.width) + 1, height: Math.ceil(box.height) + BUBBLE_MARGIN,
      });
    }
    host.shape(rects);

    const now = gazing ? `gaze ${pose.heading}` : pose.animation;
    if (now === playing) return; // The same animation keeps its place.
    playing = now;
    clearTimeout(frameTimer);
    if (gazing) {
      draw(gazeCells[pose.heading]);
      return;
    }
    const play = (index) => {
      draw(cells[index]);
      const next = index + 1;
      if (next === cells.length && !loop) return;
      frameTimer = setTimeout(play, delays[index], next % cells.length);
    };
    play(0);
  }

  host.onDress(async ({ sheet, animations, cell, gazeRow }) => {
    const image = await createImageBitmap(new Blob([sheet], { type: 'image/webp' }));
    outfit?.image.close();
    outfit = { image, animations, cell, gazeRow, outlines: new Map() };
    playing = '';
    render();
  });
  host.onPose((next) => { pose = next; render(); });

  // The window moves under the pointer, so travel is measured on screen.
  let press = null;
  let clickTimer = null;
  window.addEventListener('pointerdown', (event) => {
    if (event.button !== 0) return;
    press = { x: event.screenX, y: event.screenY, grip: { x: event.clientX, y: event.clientY }, dragging: false };
    event.target.setPointerCapture(event.pointerId);
  });
  window.addEventListener('pointermove', (event) => {
    if (!press || press.dragging) return;
    if (Math.hypot(event.screenX - press.x, event.screenY - press.y) <= DRAG_PX) return;
    press.dragging = true;
    host.drag(press.grip);
  });
  const release = (event) => {
    if (!press) return;
    const { dragging } = press;
    press = null;
    if (dragging) { host.drag(null); return; }
    if (event.type !== 'pointerup') return;
    // A second click inside the wait makes it a double-click.
    if (clickTimer) {
      clearTimeout(clickTimer);
      clickTimer = null;
      host.open();
      return;
    }
    clickTimer = setTimeout(() => { clickTimer = null; host.click(); }, DOUBLE_CLICK_MS);
  };
  window.addEventListener('pointerup', release);
  window.addEventListener('pointercancel', release);
  window.addEventListener('contextmenu', (event) => { event.preventDefault(); host.menu(); });

  host.ready();
})();
