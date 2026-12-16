# Music

When the Music model role is set in Settings → Models, `generate_music` renders the track — use this playbook to write its prompt. When the role is not set, the playbook is the fallback: write the prompt for a tool the owner runs elsewhere.

Start with the function: song, score under narration, jingle, stinger, or loop. Describe the audible result with a genre or texture, mood, groove or tempo, lead and supporting instruments, the vocal choice, and how the arrangement changes over time. Add key, BPM, or time signature only if it matters musically. If exact, measure the result and finish in an audio editor or DAW.

| Deliverable | Specify |
|---|---|
| Song with vocals | Lyric language and theme, vocalist and delivery, section changes, and where the hook lands. If lyrics are supplied, keep them verbatim unless asked to revise. Put lyric text and production notes in separate fields when supported. |
| Instrumental score or bed | Say "instrumental only" and use the toggle if available. For narration, leave space with a sparse lead, restrained dynamics, and a stable pulse; specify how to close or loop. |
| Short jingle or audio logo | One recognizable motif or short line, one build, one finish. Give the brand's pronunciation if needed. Plan a trim or separate spoken recording if timing or intelligibility must be exact. |
| Loop | Number of bars, tempo/meter when relevant, and compatible start/end harmony and texture. Avoid an intro, outro, or final reverb tail that makes the seam obvious. Check in repeated playback. |

Describe traits rather than asking for a named artist's voice or copying a recognizable melody. Use audio references you have permission to use and assign their role (groove, instrumentation, or energy). For commercial use, check the terms for the selected service and plan; don't promise licensing. Do not substitute a speech tool for a music generator.

**Example — bed under an Indonesian explainer voice-over**

```text
Instrumental only. Warm, lightly syncopated acoustic pop at about 96 BPM. Fingerpicked nylon guitar leads with a soft shaker and rounded bass; keep the arrangement sparse so Indonesian speech stays clear. Start with two bars of guitar, bring in the pulse gently, keep the middle steady, then resolve to a clean final chord. No sung or spoken vocals.
```

Use a supported duration setting if the brief calls for one, then fit the cue to picture in an editor. For a supplied-lyrics request, give the style prompt and the approved lyrics as separate copyable blocks when the app accepts them. For example, Suno Custom mode accepts lyrics separately and has an Instrumental toggle; ElevenLabs Music offers composition plans for section control on supported surfaces. Check the actual target before specifying fields or tags.

Listen for unwanted vocals, hook and language clarity, competing frequencies under dialogue, level jumps, and timing or loop seams. Revise one lever (e.g. thinner instrumentation under voice-over) rather than swapping the whole genre.

Sources: [Suno musical vocabulary](https://help.suno.com/en/articles/9010177), [Suno Custom mode](https://help.suno.com/en/articles/3726721), and [ElevenLabs Music best practices](https://elevenlabs.io/docs/overview/capabilities/music/best-practices) (arrangement, production, loops, and composition plans).
