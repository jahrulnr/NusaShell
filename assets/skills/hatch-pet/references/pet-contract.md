# Desktop pet package

New hatches use a transparent, static, lossless WebP measuring 1536×3536 pixels. The sheet has 8 columns and 17 rows of 192×208 cells. Rows 0–8 and 11–16 use the first four columns for animation. Row 0, column 6 holds the dedicated neutral gaze cell. Keep the remaining unused cells transparent.

Rows 9 and 10 hold the 16 clockwise screen-relative gaze headings in order, from 0° through 337.5° in 22.5° steps. Straight up is 0°. The 9-row standard sheet and 11-row registered gaze sheet are intermediates.

Place the reviewed WebP and its manifest together in a fresh folder under `pets/` in NusaShell Desktop's data folder using `package_pet.py`, which picks that folder by default on every platform. ChatGPT desktop reads the same format from `~/.codex/pets/`.

```json
{
  "id": "pet-name",
  "displayName": "Pet Name",
  "description": "One short sentence.",
  "spriteVersionNumber": 3,
  "spritesheetPath": "spritesheet.webp"
}
```

Earlier installed pets keep their own manifest and spritesheet. To create a new version of one, use its artwork as a reference in a fresh run.
