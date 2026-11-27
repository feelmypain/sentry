# Sentry `/btw`

Standalone side-questions are supported in normal chat, the task MainAgent, and the current task's own Worker. Type `/btw question` in the main input box to submit; an empty `/btw` or the "Side-question" button opens the history. The desktop uses a resizable side panel, and mobile uses a Drawer.

Side-question answers are generated from the agent's context snapshot at submission time, and support streaming display, follow-ups, stopping, and clearing. Closing the panel, refreshing the page, or disconnecting the SSE does not cancel the model request. Stopping only affects the current side-question; clearing cancels the side-question and deletes the side-question history while preserving the main context snapshot.

## Implementation boundaries

It builds on Go, norma v0.3.7, Next.js, and the existing Markdown / ResizablePanel / Drawer / AlertDialog components; it does not modify the norma source or add dependencies for side-questions. The Planner, Workers inherited from other tasks, and tool-type subtask promotion are out of scope for this change.

```mermaid
flowchart LR
    A[Main agent QueryDeps] --> B[Actual Provider binding]
    B --> C[Immutable structured snapshot]
    B --> D[Main agent normal tool loop]
    C --> E[(PostgreSQL latest snapshot)]
    E --> F[Snapshot + recent successful side-questions + question]
    F --> G[SideQuestionService single Provider request]
    G --> H[(Independent side-question history and usage)]
    H --> I[Accumulated answer SSE / side-question panel]
```

- `capture.go` only marks main-loop requests in `Options.Deps.CallModel / CallModelSync`. The Provider decorator sits inside the concrete model, after the routing pool's outer selection, so it records the model actually selected; compaction and summary requests do not overwrite the snapshot.
- Snapshots are published at request start, on a complete model reply, and at the run's terminal state. A reply still being generated is not published; tool calls stay paired via norma's `MessagesForAPI`, and tool results enter the snapshot on the next main model request or at the run's terminal state. A stream abort keeps the last valid boundary.
- The snapshot is a JSON deep copy that preserves structured messages, the system prompt, tool definitions, and generation parameters. Model inference holds no snapshot lock or database transaction.
- `SideQuestionService` calls the concrete Provider; it first generates a side-question summary when necessary, and the final answer is allowed one retry after reduction only on the first context overflow and before any text/tool call has been emitted. It creates no agent session and does not connect to the tool executor, main transcript, activity stream, or task graph, nor does it go through the task's model-switch chain. The answer keeps the tool definitions for compatibility with existing structured tool context; summary requests provide no tools. Newly returned tool calls have no execution path.
- One running request per parent session, at most four per service process, with a 120-second timeout per request. Side-questions use an independent cancellation context under the service's lifecycle.
- A side-question request keeps a reference to the model configuration and a non-sensitive identity summary; credentials are fetched from the existing configuration at request time. If the configuration is deleted, or identity fields such as the model, protocol, or address change, running the main agent to update the snapshot is required first. Tests do not change the product's default model.

## Persistence and recovery

`db/schema.sql` creates `side_question_sessions` and `side_question_requests` automatically. The former stores the parent resource, latest snapshot, run number, version, and clear version; the latter stores the question, accumulated answer, status, model, snapshot time, usage, event sequence number, and pagination sequence number.

The parent-session key uses the conversation ID, or task ID + exploration ID + intent ID. Workers are not named with reusable execution slots.

Snapshots are merged and written per parent session, flushed every 250 ms, with the database comparing `(run_id, version)` to prevent an older version from overwriting a newer one. The selected snapshot is saved again before the side-question is submitted. After a successful save the large in-memory snapshot is released; on failure the pending version is kept. Accumulated answer content is written at most every 250 ms as streamed events arrive, and the terminal state is saved immediately with bounded retries on a database error.

On startup the service marks leftover `running` requests as `interrupted`, keeps the partial answer and usage already persisted, and does not replay the request automatically. The most recently saved context can be used directly for the next question. When an old session has no snapshot, running the main agent first is required; the context is not rebuilt from the UI activity record.

A clear operation increments the clear version and deletes the requests; conditional updates prevent a late callback from writing back. Physical parent-resource deletion relies on foreign-key cascades, Worker logical deletion deletes the side-question data in the same transaction and rejects subsequent late snapshots. Task archiving first blocks new requests, waits for the main flow to stop, then cancels and waits for side-questions to persist; the archive format is v3 and is also compatible with v1/v2 that lack the side-question tables.

History is kept in full and returned by ordinal cursor, up to 20 per page. A model request replays at most the 20 most recent successful exchanges verbatim, while also limiting the replay amount by token budget; older exchanges maintain an independent rolling summary. When the main context exceeds budget, only the old part of the side-question copy is summarized, keeping recent structured tool calls and results. The summary, preparation progress, and usage are all subject to the side-question's concurrency, cancellation, and 120-second timeout limits. See [Context budget and open-source references](CONTEXT_BUDGET.md) for details.

## HTTP contract

The following paths serve as `{parent}`, reusing the existing authentication and resource checks:

- `/api/conversations/{id}`
- `/api/tasks/{id}/chat`
- `/api/tasks/{id}/intents/{iid}`

| Request | Response and behavior |
| --- | --- |
| `GET {parent}/side-questions?before={ordinal}` | `items` ordered newest to oldest, a separate `current` run status, `snapshot` metadata, and `next_cursor`; a cursor of 0 means the latest page / no next page |
| `POST {parent}/side-questions` | JSON `{ "question": "…", "client_request_id": "UUID" }`; a new request returns 202 and the request object; an identical ID and question returns the existing object with 200 |
| `DELETE {parent}/side-questions` | cancels and clears the current parent session's side-questions |
| `GET /api/side-questions/{requestID}/events` | `snapshot` SSE events, with `id` as an increasing sequence number and `data` as the complete accumulated request object; sends `cleared` on clear |
| `POST /api/side-questions/{requestID}/cancel` | explicit cancellation; the terminal state can be read from history or SSE |

The question limit is 4000 characters. No snapshot, a model-configuration change, a busy same parent session, or an idempotency-ID conflict returns 409; the global concurrency limit returns 429. Every SSE connection first sends the accumulated state and does not rely on text fragments the client received earlier. The frontend merges by request ID + sequence number and discards old callbacks when switching parent session or clearing.

## References

For the standalone request, see [Grok CLI side-question.ts (pinned commit)](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/utils/side-question.ts), and for run isolation, see [OpenCode (pinned commit)](https://github.com/anomalyco/opencode/tree/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b). Sentry's context uses norma's structured messages and does not splice text together from frontend logs.
