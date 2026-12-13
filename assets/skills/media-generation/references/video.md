# Video

Start with the clip's job and the final frame the viewer should remember. For short clips, default to one shot with one primary action and a clear start, progression, and end. A longer narrative is usually easier to control as a shot list with one prompt per shot; do not assume the generator interprets cuts or exact timestamps as an editor would.

| Mode | Write first |
|---|---|
| Text-to-video | Opening framing, subject and setting, then subject action, camera behavior and pace, and where the shot lands. Add lighting and style only as needed. |
| Image-to-video | Use the supplied still as the opening frame if supported. Focus on what moves and what stays still: subject, environment, and camera. Don't redescribe the whole image or demand a conflicting opening composition. |
| Storyboard or first/last frames | Note each shot's purpose, framing, action, and handoff. Use a specific frame for the required start/end only where supported. Plan cuts or holds externally when the timing must be exact. |

Fit the action to the available runtime. Name direction or speed where it matters (e.g. "a slow left-to-right slide", not merely "dynamic camera"). Keep screen direction, lighting, wardrobe or SKU, and environment consistent across connected shots. Use the same approved look as an anchor, not necessarily the same opening frame. For a loop, end in a compatible pose, framing, and lighting state, then inspect the seam in repeated playback.

When the model supports native audio, give it as a separate cue in the prompt or through the documented controls: speaker and exact line, language, relevant ambience, and any event-synced sound. Keep lines short enough for the shot. For silent or visual-only targets, deliver audio and captions as post-production notes rather than promising they will render or sync.

**Example — animate a product still for a short vertical ad**

```text
The camera pushes in slowly and smoothly toward the bottle. The bottle stays planted and upright; keep the front label facing camera. A few droplets slide down the glass while the background stays still. Ease to a stop and hold on the label for the final beat.
```

Input: the approved vertical packshot as the first frame, if supported. Use available duration/aspect controls; put any end-card text in the edit. Before delivery, check motion continuity, subject and label drift, start and end frames, crop, and audio sync when applicable. If only one thing failed, revise that cue instead of adding more camera instructions.

Sources: [Runway Academy Prompting Guide](https://academy.runwayml.com/guides/prompting-guide) (motion-first image-to-video and temporal progression); [Google DeepMind Veo prompt guide](https://deepmind.google/models/veo/prompt-guide/) (framing, dialogue, and sound).
