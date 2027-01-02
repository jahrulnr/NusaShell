# Work in a persona

A persona sets how a thread's assistant approaches its work: standing instructions added to every turn, and optionally the model the thread switches to. Pick one per thread, and switch whenever the work changes.

NusaShell ships four:

- **Default** — the general-purpose assistant, with nothing added.
- **Agent** — coding, operations, and anything else in IT: reads before it changes, finds root causes, and proves its work with builds and tests.
- **Content Creator** — writing, media generation, video editing, Remotion, and other made work: makes the artifact itself and shows it inline.
- **Researcher** — research and assessment: several independent sources, citations for every claim, and confidence stated plainly.

## Pick a persona

- **A new thread:** choose a chip above the composer. The question over the composer changes with it, and the thread starts on that persona. The chips appear in the default Agent mode only — image, video, and speech rooms have no persona.
- **An existing thread:** open the thread-settings chip at the left of the composer and pick another in its **Persona** tab (on a phone the chip is the wide button next to the attach icon). The switch applies from the next turn; a turn that is running keeps the persona it started with.

If the persona suggests a model, the thread moves to that model too, with the reasoning effort and upstream, or the agent's session options, the persona sets. You can still pick another model for the thread afterwards. In a new thread, going back to a persona that suggests no model also brings back the model you had. On an [SSH machine](ssh-machines.md) or in a [container](docker-machines.md) a suggested agent is skipped, since agents run on this computer only: the persona applies and the model stays.

## Make your own

Open **Settings → Personas** and select **New**, or **New persona** at the bottom of the **Persona** tab of the composer's thread-settings chip. Give it a name, an icon, a one-line description, and its instructions (up to 16 KB). Under **Model**, choose the model the persona should bring, or leave it empty to keep each thread's own model. For a provider model, also pick the reasoning effort and, on an aggregator, the upstream. For an ACP agent, pick its reasoning effort when its catalog offers one, and select **Choose options** to set its session options, such as its mode; this starts the agent to read what it offers. Options you leave unset stay on the agent's default.

The built-in personas can be rewritten the same way. A rewritten one is marked **Edited**, and **Reset** returns it to how NusaShell ships it. Your own personas can be deleted; threads on a deleted persona go back to Default from their next turn.

The editor's **Use learned style** toggle — *"Lets this persona match the owner's learned style. Its own instructions still win."* — adds what the nightly memory pass learned about how the owner likes to be answered to the persona's section. It ships on for Default and off for the other built-ins and your own personas; the owner's profile files and the persona's own instructions still win where they differ.

## How it reaches the model

A thread on an API provider reads the persona after NusaShell's own instructions, on every turn. An ACP agent gets it as session context with the next prompt after each switch, and is told when the thread goes back to Default. A persona never overrides safety rules, tool permissions, or your own message.

## Related guides

- [Connect a model](connect-a-model.md)
- [Use an ACP agent](use-an-agent.md)
- [Organize work with projects](projects-and-folders.md)
