# Photo editing

Write the edit as **base → target → change → blend → preserve**. Point at the target by location, nearby objects, or a supported mask/selection. Be explicit about what a second reference controls. Use the original or a clean approved master; long edit chains can drift.

| Operation | Direction that matters |
|---|---|
| Retouch or restore | Describe the actual damage or adjustment. Keep grain, skin texture and identifying features. Separate repair from speculative reconstruction or colorization. |
| Remove or replace an object | Identify one object and its dependent shadow or reflection. Describe how the revealed surface continues or how the replacement matches perspective and lighting. |
| Swap a background or composite | Lock the subject and important edges. Match camera height, scale, light direction, contact shadows and reflections. Use separate layers when a supplied asset must be unchanged. |
| Extend the canvas (outpaint) | State output shape and which edges extend. Preserve the original framing in the old bounds; describe how lines, texture, perspective or sky continue beyond them. |

A mask is a tool input, not an instruction the prompt can create by mentioning it. Use a local selection or mask if the tool offers one; describe its scope separately from the text prompt. If exact preservation outside the edit is required, use a non-destructive layer or composite the edited region over the original and compare. Prefer a regular editor for deterministic crops, rotation, exposure or pixel-preserving compositing rather than regenerating an image. In Photoshop Generative Fill, a selected area can be filled from its surroundings with an empty prompt; don't assume other editors behave that way.

**Example — local clutter removal**

```text
Edit image 1. Remove only the red mug at the front-right edge of the desk and its shadow. Continue the oak grain through that footprint, matching the grain direction and window light from the left. Preserve the laptop, hands, desk edge, camera viewpoint and the rest of the photo unchanged.
```

If available, select the mug and its shadow, excluding the laptop and hands. Inspect edges, seams, tonal shifts and areas that were meant to remain untouched. If the model drifts, restart from the clean master and narrow the selection instead of stacking broad corrections.

Sources: [OpenAI Image prompting](https://developers.openai.com/api/docs/guides/image-prompting) (targeted changes and compositing for exact preservation); [Adobe Photoshop Generative Fill](https://helpx.adobe.com/photoshop/desktop/create-open-import-images/create-images/edit-images-with-generative-fill.html) (selection and optional empty prompt).
