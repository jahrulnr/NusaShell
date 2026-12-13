# Illustration and information design

Choose whether the image explores a look or communicates facts. Use a generator for visual exploration, illustrations, and treatments; use editable layout, data charts, or diagram tools when labels, numbers, connectivity, or alignment are the deliverable.

| Deliverable | Put in the prompt |
|---|---|
| Editorial or educational illustration | One concept or visual metaphor, a focal point, relative size/position, medium, line quality, and a limited palette |
| Character or environment concept art | Intended scale, silhouette, material language, and the perspective that demonstrates the design; lock the approved anchor across views |
| Icons or stickers | One metaphor per icon, matching grid, stroke weight, corner radius, and spacing; inspect at the smallest size. Verify actual alpha if transparency is required. |
| Diagram, infographic, or slide visual | Reading direction, visual hierarchy, explicit nodes and arrows, approved short strings, and reserved space for title and labels |

For a diagram draft, list each relationship explicitly (including arrow direction) and quote approved labels. Do not invent data, logos, labels, axes, units, or process steps. Verify each connection and label against the source; for final, exact results use editable text and deterministic drawing (e.g. Mermaid, a vector editor, or a chart tool) and generate only decorative assets if needed.

**Example — visual assets for a three-step onboarding slide**

```text
Create three matching flat editorial icons for an onboarding slide: an envelope with one folded corner, a key with a circular bow, and a dashboard with three simple cards. Show them left to right, equally sized on a shared baseline, with ample empty space between them for arrows added later. Rounded outlines, consistent line weight, navy ink with one muted mint accent, plain warm-white background. Leave blank space beneath each icon for editable labels. Artwork only, no letters or numbers.
```

Build the slide separately with arrows `Invite → Verify → Start` and verify at presentation size. For a collection, test the hardest icon at its real size before generating the rest.

Sources: [OpenAI Image prompting](https://developers.openai.com/api/docs/guides/image-prompting) (layout, labels, and connected objects); [Google Cloud Nano Banana prompting guide](https://cloud.google.com/blog/products/ai-machine-learning/ultimate-prompting-guide-for-nano-banana) (layered design and editable assets).
