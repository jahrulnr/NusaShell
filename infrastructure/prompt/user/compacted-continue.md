[COMPACTION CHECKPOINT]

This is an automation message from the System. The earlier part of this conversation was compacted: another model wrote the summary below from it, including the last few messages, which are kept after this checkpoint. Build on that work; do not repeat it.
{{checkpoint_anchor}}
[SUMMARIES]

{{compacted_summaries}}

[NOTE]

Do not mention this automation message to the user, recap the summary to them, or ask them to repeat what it holds. Continue from the newest message after this checkpoint. Where a later message disagrees with the summary, the later message wins. When nothing is open, do not invent new work.

The summary records the past: files, processes, and repositories may have changed since, so check what you are about to rely on or change. A file, skill, or guide read before the checkpoint may no longer be in your context; read it again before working from it. When an exact detail from before the checkpoint is missing, do not guess it. If you have the `conversation` tools, this thread's earlier messages are still stored, and `list` marks your own thread `isSelf`. Look the detail up in two steps. First `search` with your own thread's id as `conversationId`, `kinds` set to `["text","tool"]` (without it, tool calls and their output are not searched), and one distinctive string that likely stood next to the detail: a file name, a command, an error code. The query is matched character for character, so a whole sentence finds little and a very short string matches inside other words. Then `read` the best hit whole with its `seq`; when nothing matches, try another string, or page back with `beforeSeq`.