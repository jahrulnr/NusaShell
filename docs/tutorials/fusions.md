# Pair two runtimes in a fusion

A fusion puts two runtimes on one thread. The **lead** talks with you, plans the work, and reviews it. The **sidekick** does the hands-on part the lead hands it: exploring, implementing, and verifying. A common pairing is a strong model as the lead and a faster, cheaper one as the sidekick, so the expensive model spends its time on decisions instead of on reading files and running commands.

Either side can be an API model or an ACP agent, so any of the four pairings works: API + API, API + ACP, ACP + API, and ACP + ACP. A side can also be a [model combo](combos.md), so another model takes over when that side's first one cannot answer.

## Create a fusion

1. Open **Settings → Fusions** and select **New**.
2. Give it a name, such as *Opus + Sonnet*, and optionally a one-line description.
3. Under **Lead**, pick the runtime that should talk with you and plan. Use a strong model here: it judges, decides, and reviews, so its mistakes cost the most. Under **Sidekick**, pick the one that should do the work. A medium-to-low model that can code fits, because this side does the most work. Both lists are the same model picker the composer uses, with API models and ACP agents.
4. For an API sidekick, you can also set its reasoning effort.
5. Optionally, under **Critic**, pick a reviewer. See [Add a critic](#add-a-critic).
6. Save.

A fusion with an agent as its lead or sidekick runs on this computer only. To use a fusion on an [SSH machine](ssh-machines.md) or in a [container](docker-machines.md), make both of them API models. An agent critic does not keep the thread here, but it cannot review a thread on another machine.

Both sides need a model or agent that is already set up: [connect a provider](connect-a-model.md) or [add an agent](use-an-agent.md) first.

## Use it in a thread

Open the thread-settings chip in the composer and its **Model** tab. Your fusions have their own **Fusions** chip beside the providers, and their own group in the full list. Pick one, and the thread runs on the fusion's lead. The picker shows both sides, and the chip shows the fusion's name.

To make a fusion the default for new threads, pick it in **Settings → Models → New threads**. That choice is exclusive with the agent, provider+model, and effort picks there because the fusion owns its sides' runtimes and efforts; choosing one side clears the other. A new thread then starts as that fusion's lead, while the sidekick still opens only on the first handoff. Chat channels and the task roles do not take a fusion.

If that fusion is deleted after becoming the default, Settings keeps its id marked **(no longer offered)** rather than pretending it still exists. A fresh thread no longer binds it: the server clears the missing fusion before saving the room and runs the plain runtime the send carried; without a usable runtime the send fails as an ordinary validation error, never as a dangling fusion.

Then work with the lead as usual. When the lead decides part of the work should go to the sidekick, it writes a brief and hands it off:

- **The first handoff opens the sidekick.** It is a separate thread in the same project, folders, and environment, with its own context window. When the lead is an ACP agent, NusaShell reserves that room before the lead's first session opens and attaches both room stores to the lead's session; the sidekick still receives no prompt and stays hidden until the first brief. The lead can therefore inspect the sidekick's messages and `tool-output/` files as soon as it hands work off. Contact-scoped or AlwaysAsk sessions never receive these room-store roots.
- **Every later handoff continues the same sidekick.** It keeps what it learned, so the lead does not have to repeat earlier context. A thread has one sidekick, never more.
- **The lead waits for the report.** The sidekick ends each handoff with a report: what it did, how it checked it, and anything it needs. The lead reviews that report before it tells you the work is done. The report is the sidekick's closing text — what it wrote after its last tool call — so its progress notes along the way do not stand in for it. A report longer than 16,000 characters is cut in the lead's answer, and the lead can read it whole from the sidekick thread.
- **The lead can hand off without waiting.** A brief sent with `wait: false` returns as soon as the sidekick has it, so the lead can do independent work in the meantime, then wait for the report before it answers you.
- **The lead waits for the report.** While a wait call is open the lead does not poll the sidekick. A message or a permission request can end the wait early; a configured window can also release it while the sidekick keeps working. Each release may cause another model request with the full context. An ACP client may end a call earlier on its own deadline.
- **Stopping the lead stops the handoff.** If you stop the lead's turn while it waits on the sidekick, the sidekick's work stops too. Its context stays for the next handoff.
- **The lead can redirect or stop the sidekick.** A brief sent while the sidekick works is folded in as an update to the work in flight, so the lead uses it to redirect, not to queue the next task: it hands work over one task at a time and briefs the next after reviewing the report. Stopping keeps its context for the next handoff.

## Add a critic

A critic is a third, optional side. It reviews the lead's plan before the work starts and the finished change before the lead tells you it is done. It only reports: it does not change your project and never talks to you. The sidekick stays the only side the lead gives work to.

Use a strong model from a different family than the sidekick. A weak critic, or one from the same family, misses the same things, and a wrong critique costs a second round of work. This is advice: NusaShell saves any choice, also the sidekick's own model.

- **When it runs.** The lead decides, following its instructions: once for the plan and once for the result. It skips both for small changes. A cheap lead can forget; if a review matters to you, ask for it.
- **What it sees.** Only what the lead sends and what it looks up itself. It does not know your conversation.
- **What you see.** The first review opens a thread for the critic, in the same project, folders, and environment. The lead thread then shows a **Critic** row above its composer, next to the Sidekick row. It works the same way: it says whether the critic is working, **Open** takes you to its thread, and **Stop** cancels the running review. The review itself also shows in the lead's thread, in the card of the `critic` call. Findings give a severity, location, consequence, and smallest fix. "No findings" is a valid answer.
- **The lead does not have to wait.** It can ask for a review, work on something else, for example in another repository, and collect the review later. The critic takes one review at a time.
- **Who decides.** The lead checks each finding and keeps or rejects it. The sidekick makes the fixes.
- **When it fails.** The lead goes on without the review and tells you. If you stop the lead's turn while it uses the critic, the review stops too.

**Room** on the Critic card sets what the critic remembers:

- **New room** empties the critic's thread before each review. Every review judges the work without the critic's earlier opinions, and stays cheap. This is the default. Only the latest review stays in the critic's thread; the lead's thread keeps them all.
- **Reuse room** keeps the thread, so the critic can check what became of its earlier findings. Its context grows with each review.

A critic works with the tools its model or agent has, because an accurate review sometimes needs a test run. Its instructions tell it to change nothing in your project, and to remove any probe it wrote before it answers. NusaShell does not enforce that. To limit an agent critic, pick a mode of its own on the card, such as its plan mode.

To remove the critic, select **Remove** on its card and save. Its thread closes when the lead's next turn starts, and the lead can still read it for 24 hours. Adding or removing one changes the lead's tools, so each open thread on the fusion pays full price for its next request once.

## What the lead knows about each side

The lead is told whether its sidekick and critic can read images, so it does not hand a screenshot check to a model that cannot see it. For an API side it is also told the context window, when the provider declares one.

NusaShell takes this from the provider or the agent. When neither says, it looks the model up in the public [models.dev](https://models.dev) list, which it downloads once a day; the request carries nothing about you or your threads. A model found in neither place is reported as unknown, and the lead treats it as unable to see images until it shows otherwise.

Two cases stay unknown for a while. An agent side with no model set, and none picked in its options or defaults, runs on the agent's own default, which NusaShell cannot name. And what an agent reports about its models is read when a session with it opens, so a newly added agent is unknown until then unless models.dev lists its models.

## Configure the wait

In **Settings → Fusions**, edit **Sidekick wait** for the lead's harness. The target is 1–1440 whole minutes, default 5. Under 5 minutes NusaShell uses the full target, so 1 minute gives a 60-second window. From 5 minutes it subtracts 30 seconds, so 5 minutes gives a 270-second window and 30 gives 1770 seconds. This limits one wait call, not the sidekick's work. The default checkbox allows a progress-capable client to wait without periodic NusaShell releases; turn it off to enforce the window even with progress. Without progress the window always applies. Reset restores both defaults in the draft; save to apply them. The setting applies to every thread using that Fusion on its next wait call, not to a wait already running.

Progress does not override an external client's hard timeout. The margin cannot guarantee a cache hit: provider retention varies and inference time can consume cache lifetime before the wait starts. A longer wait can miss a cache; a shorter one may require more full-context reads. Choose based on the actual harness and provider rather than assuming a universal optimum.

## Follow the sidekick and the critic

Sidekick and critic threads are not listed with your other threads. Once the first handoff opens one, the lead thread shows a **Sidekick** row above its composer — beside any steered or queued messages — that says whether the sidekick is working, waiting on you, idle, or has handoffs waiting; **Open** takes you to its thread. While it works, the row shows elapsed time; **Stop**, beside the sidekick's name, asks first and then cancels just the sidekick’s turn, even while it waits on you. To start the sidekick over, run `/clear` in its thread: the history and the agent's session are dropped, and the next handoff starts from a fresh context. When there is more than one thing to show, the rows fold into a single line that names them, such as “Sidekick idle · Critic working · 2 running”; select it to see every row, and **Show less** to fold it again. The model picker's fusion footer links to the sidekick thread too. A banner at the top of the sidekick thread links back to the lead.

The **Critic** row works the same way for the critic's thread.

You can type in either thread, but that message goes to that side only; the lead does not see it. In most cases, talk to the lead and let it relay.

The model, effort, and session options of both sides come from the fusion, so their threads do not offer them. Change them in **Settings → Fusions**.

When the sidekick or the critic needs your permission for an action, the approval waits in its thread. The lead is told that it is waiting on you, and its row says **Waiting on you**; open the thread to answer.

## Leave or change a fusion

- **Leave:** pick a plain model or agent in the picker. The thread runs that runtime alone from its next turn, and the fusion tools go away. The sidekick and critic threads are detached at once: that context belonged to the fusion, so it cannot silently keep working as another runtime. For 24 hours the lead can still read or export them by id; they cannot take new work, and cleanup then deletes their files.
- **Change:** pick another fusion. The old sidekick and critic are detached the same way; the next handoff opens fresh ones on the new fusion. Picking the fusion the thread already runs keeps them and their context.
- **Edit:** a changed sidekick or critic applies to its next turn, and its thread names the new model right away. It keeps its thread and history. A changed lead applies when you pick the fusion again in a thread.
- **Delete:** threads that led the fusion run their lead alone from their next turn; their sidekick and critic are detached with the same 24-hour read/export retention.

Deleting a lead thread also deletes its sidekick and critic threads.

## How it works

The lead gets four tools, `sidekick`, `sidekick_wait`, `sidekick_answer`, and `sidekick_stop`, from a built-in `fusion` MCP server. With a critic it also gets `critic`, `critic_wait`, and `critic_answer` to answer the critic's questions. NusaShell attaches that server only while a thread leads a fusion: an ACP agent reaches it through its MCP relay, and an API model gets the tools directly. Picking a plain runtime detaches it.

The lead can hand off with `wait: false` and end its turn. A completion names the sidekick and its report when it finishes, or tells the lead when the sidekick asks a question or needs your approval. A review works the same way. An idle lead wakes, and a busy lead reads the completion on its next turn. A report or review the lead already received from a handoff or a wait counts as read as soon as the call returns. If a turn fails with a public 4xx/5xx error, unread completions are held for you: other turns and automatic wakes leave them pending, and your own message, edit, resume, or mid-turn steer carries them and releases the hold.

When the sidekick asks a question with its own ask tool, the lead's wait ends with the question, including its choices and whether it blocks. If an answer fails, the next wait can deliver the open question again. The lead answers what is within its brief with `sidekick_answer`, and brings you what needs your decision. You can also answer it yourself in the sidekick thread; the first answer counts, and an answer from the lead is marked as the lead's. A permission the sidekick asks for is always yours.

Each side also gets role instructions. The lead's cover when to delegate, what a brief must contain (the goal, the settled plan, files not to touch, how to verify, what evidence to return), how to hand work over one chapter at a time, and how to review a report. Rendered evidence is split the same way: the sidekick builds, runs, and captures the screenshots; the lead judges them. The sidekick's cover following the lead's plan, verifying its own work, and reporting with evidence. Only briefs and reports pass between the two; each keeps its own context.

## Related guides

- [Connect a model](connect-a-model.md)
- [Use an ACP agent](use-an-agent.md)
- [Work in a persona](personas.md)
