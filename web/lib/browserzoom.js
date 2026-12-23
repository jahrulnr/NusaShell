// The page zoom steps the Browser options menu offers, in percent.
const STEPS = [50, 67, 75, 80, 90, 100, 110, 125, 150, 175, 200];

// zoomStep is the next step above (1) or below (-1) percent, null at the end.
export function zoomStep(percent, dir) {
  const step = dir > 0 ? STEPS.find((s) => s > percent) : STEPS.findLast((s) => s < percent);
  return step ?? null;
}
