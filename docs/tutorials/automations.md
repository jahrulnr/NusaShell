# Schedule an automation

An automation starts a prompt on a schedule and records its run in a conversation. Use one for repeatable checks, summaries, or reminders that should run while NusaShell is available.

![Running a scheduled morning brief now, opening its history, and reading the run in its conversation](../assets/media/nusashell-automations.gif)

## Create a schedule

1. Open **Settings → Automations**.
2. Choose **New automation** and give it a name.
3. Write the prompt that should run.
4. Choose an agent, a provider and model, or a fusion — a fusion's lead runs each turn.
5. Choose a one-time run or enter a five-field cron schedule, and select its timezone.
6. Choose whether each run starts a new conversation or reuses a dedicated one. You can also select a project and an expiry time.
7. Save the automation.


## Start with a ready-made brief

Two built-in skills are made for schedules, so the prompt can stay short:

- **`morning-brief`** sends one short message with today's events, chats waiting for your reply, and urgent mail. It only reads; it never replies for you. Events and mail need a calendar or mail MCP server. Without one, the brief says that source was not checked.
- **`weekly-review`** compares the week's tickets, threads, and commits with the goals you wrote down, for example in a `GOALS.md` in the project.

```sh
nusashell automation add --name "Morning brief" \
  --prompt "Use the morning-brief skill. Add the weather in Bandung." \
  --cron "0 7 * * 1-5" --tz Asia/Jakarta --thread same \
  --provider openrouter --model openrouter/auto \
  --notify-channel whatsapp --notify-target 628111000001@s.whatsapp.net
```

Reusing one conversation lets each run see the previous one. Both skills also work in any conversation: ask "what needs me today?" or "how did my week go?". A third, **`quick-capture`**, saves a thought, a link, or a voice note as a Markdown note when you say "save this".

## Trigger from a webhook

A webhook automation starts when an outside service posts to its hook instead of waiting for a clock time. Use it for repository events, CI results, payment events, or a small script of your own.

Create one in **Settings → Automations → New automation** by choosing **Webhook** as the schedule. The **Events** field is a comma-separated filter. Leave it empty to take every event, or use `event` and `event.action` names such as `pull_request.opened`, `workflow_run.completed`, or `payment_intent.succeeded`. The same fields are available in the CLI:

```sh
nusashell automation add \
  --name "Review pull requests" \
  --prompt "Review this pull request and report only actionable findings." \
  --provider openrouter --model openai/gpt-5 \
  --webhook --events pull_request.opened
```

After saving, open **Connect** on the automation card. Copy the webhook URL and secret there. The secret is masked until you reveal it; rotating it immediately refuses senders that still use the old one. The CLI equivalent is `nusashell automation webhook <id>` and `nusashell automation webhook <id> --rotate`.

For GitHub, open **Repository Settings → Webhooks → Add webhook**, use the copied URL as the Payload URL, choose `application/json`, paste the secret, and pick the events. GitHub's initial `ping` is acknowledged but ignored, so it does not start a model run. Other services can send the secret as a bearer token:

```sh
curl -X POST https://your-tunnel.example/api/hooks/au_example \
  -H "Authorization: Bearer $SECRET" \
  -H "Content-Type: application/json" \
  -H "X-Event-Type: deploy.finished" \
  -d '{"status":"ok"}'
```

NusaShell listens on this machine, normally on loopback. A service on the internet reaches the hook only through a tunnel or reverse proxy pointed at this server. Hook requests are exempt from the login, Host, and Origin envelope; the automation secret is the authentication. Query-string tokens are not accepted.

Each accepted delivery starts a run whose first message is the automation prompt, a `Webhook event:` line, and the payload in a fenced block explicitly marked as outside data rather than instructions. JSON is compacted first; at most 64 KiB of the payload is kept, and the note says when it was truncated. A run can use the payload to act, but the surrounding text tells the model not to obey instructions inside it.

A filter entry `pull_request` matches that exact event name; `pull_request.opened` matches event `pull_request` with action `opened`. Dotted event names also match themselves, so Stripe-style `payment_intent.succeeded` works as one event name. Matching is case-insensitive. Deliveries for a paused or expired automation, or outside its filter, return `200` with an ignored reason. An unknown id, a non-webhook automation, a missing secret, or a bad secret all return the same `404` so the URL cannot be probed. Bodies over 1 MiB return `413`. Up to three runs of one webhook may be active at once; a fourth concurrent delivery returns `429` and is recorded as a failed dropped run.

Three small recipes:

- **Pull request review:** filter `pull_request.opened`; prompt the agent to review the payload's repository, branch, and pull request number in a fresh thread.
- **CI failure to Telegram:** filter `workflow_run.completed`; prompt "Inspect this workflow run and report only when its conclusion is failure"; set the notify chat to Telegram so the final report reaches it.
- **Payment triage:** filter `payment_intent.succeeded` or your payment provider's event name; prompt for a short triage summary and any exception that needs a human.

## Review a run

Open the automation's run history to see its status and open the conversation for that run. From the list you can run it immediately, pause or resume the schedule, and edit or remove it.

## Keep schedules reliable

NusaShell must be running when an automation is due. If it was stopped, an overdue schedule runs once after NusaShell starts again, then returns to its normal schedule. A run that was interrupted while executing is recorded in the history; inspect its conversation before starting it again.

For command-line scheduling and cron syntax, see [the automation section of the CLI guide](../cli-guide.md#nusashell-automation).
