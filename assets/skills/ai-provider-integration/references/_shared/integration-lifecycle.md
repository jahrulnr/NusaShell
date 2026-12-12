# AI integration lifecycle in an application

Read this for the application boundary. The selected endpoint or agent
contract defines the wire and exact meaning of its events.

| Concern | What the application decides |
|---|---|
| Capabilities | Start from the feature's required input, result, and actions. Check the selected peer's documented or negotiated support before offering a choice or sending anything optional. If a requirement is unsupported, report it or use a fallback that still satisfies the feature. |
| State and identity | Decide who owns the transcript, outstanding actions, and configuration. Keep the app operation ID separate from upstream request, session, and job handles. Reconnect and start-over are different actions. |
| Progress | Incremental content or notifications may arrive before the result is usable. Match updates to the right operation and, where appropriate, the item being changed. Append deltas, apply replacements, and handle unknown events according to the contract rather than treating all updates as text. |
| Terminal result | Distinguish success, refusal or limits, failure, and cancellation. Acknowledgment, a first chunk, a tool finishing, and a closed connection are not proof of success. Persist or publish the final result only when its contract is satisfied. |
| Error and retry | Distinguish rejection before start from failure after acceptance and loss of the connection with an unknown outcome. Bound retries and use documented backoff. If work might have run, reconcile against the upstream state or a supported idempotency mechanism instead of resubmitting blindly. |
| Deadline and cancel | Bound startup, progress waits, and total work as appropriate. Invoke upstream cancellation when supported and distinguish confirmed cancellation from simply giving up the local wait. Don't silently label partial output complete. |

For the first vertical slice, use a fake peer that accepts the real request
shape and emits a representative success and failure. Add partial output,
cancel, lost connection, or replay tests when the feature relies on those
paths. A fake verifies your application's interpretation of the contract;
a smoke test against a real target verifies what that target offers.
