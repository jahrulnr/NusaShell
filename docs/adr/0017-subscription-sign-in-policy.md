# ADR-0017: Subscription sign-ins NusaShell will not offer

## Status

**Accepted — 2026-12-15.** Decided by the project lead (@zebra) on ticket
#226. The vendor terms quoted below were read on their own pages on
2026-12-15. This is a policy, not a feature: no code changes with this ADR.

## Context

Some vendors let a person use a paid chat subscription instead of a metered
API key. NusaShell already signs in with a ChatGPT plan (#221) and with
OpenRouter (#223), and a GitHub Copilot sign-in is tracked on #222, because
those vendors allow it.
Two vendors with popular subscriptions forbid third-party software from using
their subscription sign-in:

- **Anthropic** (Claude Free, Pro, Max, Ultra). The Claude Code legal page
  says: "OAuth authentication is intended exclusively for purchasers of Claude
  Free, Pro, Max, Ultra, Team, and Enterprise subscription plans and is
  designed to support ordinary use of Claude Code and other native Anthropic
  applications." It also says: "Developers building products or services that
  interact with Claude's capabilities, including those using the Agent SDK,
  should use API key authentication through Claude Console or a supported
  cloud provider." And: "Anthropic does not permit third-party developers to
  offer Claude.ai login into their own applications, or to route requests
  through Free, Pro, Max, or Ultra plan credentials on behalf of their users."
  Source: <https://code.claude.com/docs/en/legal-and-compliance>.
- **Google** (Antigravity, and Gemini CLI on the same sign-in). The
  Antigravity terms forbid "using entitlements or credentials (such as OAuth
  tokens) provided by the Antigravity service directly within third-party
  software, tools, or services outside the official Antigravity runtime". The
  same terms permit "running the unmodified Antigravity harness through its
  supported interfaces—such as wrapping it with a third-party user interface
  (e.g., via agent client protocol), calling it as a tool or subagent from
  another harness". Source: <https://antigravity.google/terms>. Owners report
  account suspensions after using these tokens in third-party tools. Those
  reports are secondary sources, and Google has not confirmed the cause.

## Decision

1. NusaShell does not offer, build, or accept a sign-in that uses an Anthropic
   Claude consumer subscription (Free, Pro, Max, Ultra) or a Google
   Antigravity or Gemini CLI account's OAuth credentials to call the vendor's
   models directly. This covers a sign-in flow in NusaShell, a pasted or
   imported token, and reading the token another tool has stored.
2. To use these models, an owner uses one of the paths the vendor supports:
   - an API key (Claude Console, Google AI Studio or Gemini Enterprise), or a
     supported cloud provider (Vertex AI, Amazon Bedrock, Microsoft Foundry);
   - the vendor's own agent over ACP. NusaShell runs Claude Code or the
     Antigravity CLI as an ACP agent, the unmodified vendor harness signs in
     through the vendor's own flow, and NusaShell never sees the subscription
     credential. This is the supported way to use these subscriptions from
     NusaShell. Reading the vendor CLI's own plan usage by running its `usage`
     subcommand (for example `agy usage --json`) is part of this route: NusaShell
     runs the vendor's command and reads its output, and never reads the credential.
3. A proposal to add either sign-in is answered with this ADR. Changing it
   needs a vendor's own published permission, quoted on the ticket, and a new
   ADR that supersedes this one.

## Consequences

- Owners with only a Claude or Google subscription use NusaShell's ACP agent
  route for those models. Provider features that need a direct provider
  (native web search, media roles, compaction on the provider wire) are not
  available on that route.
- The `ai-provider-integration` skill states this rule, so a thread that reads
  it does not propose these sign-ins again.
- The other candidates surveyed on #226 are decided there, not here: xAI
  SuperGrok (no-go, no published third-party permission found), Kimi Code (API
  key only), Z.ai GLM Coding Plan (its terms restrict the quota to officially
  supported tools), MiniMax (no OAuth policy found), Qwen Code (the free OAuth
  tier ended on 2026-04-15), and cloud identity (a separate ticket).
