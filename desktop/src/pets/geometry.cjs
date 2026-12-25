'use strict';

// Where the pet stands, where its chat opens, and where it looks.

const PET_SIZE = Object.freeze({ width: 240, height: 300 });
const EDGE = 20;
const GAZE_NEAR = 40;
const GAZE_FAR = 420;

const clamp = (value, low, high) => Math.max(low, Math.min(value, Math.max(low, high)));

// keepInside moves a box the least distance that puts all of it on screen.
function keepInside(box, area) {
  return {
    ...box,
    x: Math.round(clamp(box.x, area.x, area.x + area.width - box.width)),
    y: Math.round(clamp(box.y, area.y, area.y + area.height - box.height)),
  };
}

function homePosition(area) {
  return {
    x: area.x + area.width - PET_SIZE.width - EDGE,
    y: area.y + area.height - PET_SIZE.height - EDGE,
  };
}

// popupBounds opens the chat beside the pet, feet level with it: on the
// side with more room, and shrunk only when the screen is smaller.
function popupBounds(pet, area, size) {
  const width = Math.min(size.width, area.width);
  const height = Math.min(size.height, area.height);
  const roomLeft = pet.x - area.x;
  const roomRight = area.x + area.width - (pet.x + pet.width);
  return keepInside({
    x: roomLeft >= roomRight ? pet.x - width : pet.x + pet.width,
    y: pet.y + pet.height - height,
    width,
    height,
  }, area);
}

// insideOutline tells whether a point of the window is on the pet: the test
// macOS needs, where a window cannot be cut to a shape.
function insideOutline(rects, { x, y }) {
  return rects.some((rect) => x >= rect.x && x < rect.x + rect.width && y >= rect.y && y < rect.y + rect.height);
}

// gazeHeading is the pose looking at the cursor: 0 is up, clockwise in
// sixteenths. -1 is no gaze — on top of the pet, or too far away to care.
function gazeHeading(center, cursor) {
  const dx = cursor.x - center.x;
  const dy = cursor.y - center.y;
  const distance = Math.hypot(dx, dy);
  if (distance < GAZE_NEAR || distance > GAZE_FAR) return -1;
  const degrees = (Math.atan2(dx, -dy) * 180) / Math.PI;
  return Math.floor((((degrees + 360) % 360) + 11.25) / 22.5) % 16;
}

module.exports = { PET_SIZE, gazeHeading, homePosition, insideOutline, keepInside, popupBounds };
