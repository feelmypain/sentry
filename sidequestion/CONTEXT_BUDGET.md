# Side-question long conversations and context budget

Fixed 2026-09-11. The original implementation treated the character count of the request JSON directly as tokens and inherited the main task's 32K output reservation, so when there was a lot of HTML, JS, or tool output it would reject normal side-questions prematurely.

## Review of open-source implementations

- [Grok CLI side-question context](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/agent/agent.ts#L739): extracts snippets from the most recent user and assistant text, with a character budget of about 2000 and at most 400 characters taken per item. It does not maintain a continuous side-question history on this path.
- [Grok CLI standalone request](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/utils/side-question.ts): independent cancellation signal; a 2048-token output limit when the model supports it; no tools.
- [Grok CLI main-session compaction](https://github.com/superagent-ai/grok-cli/blob/fb97af83f06dca873281d60168430f06c8de6324/src/agent/compaction.ts): estimates tokens, keeps recent content, folds new content into the old summary, and handles cross-turn truncation.
- [OpenCode session compaction](https://github.com/anomalyco/opencode/blob/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b/packages/core/src/session/compaction.ts): full request estimation, output/buffer reservation, recent content plus a rolling summary, and tool-free summary requests; this implementation defaults to a recent budget of 8000 and a summary output limit of 4096 tokens.
- [OpenCode overflow recovery](https://github.com/anomalyco/opencode/blob/b3f1a96c6dd7adeb28b36dd11add1998fc84d67b/packages/core/src/session/runner/llm.ts): attempts overflow recovery only before any assistant output has started, and the recovered call does not re-enter the same overflow-recovery path.

Sentry borrows the ideas of an independent output budget, recent content plus a rolling summary, and bounded recovery. It keeps norma v0.3.6's structured messages and tool pairing, does not copy Grok's text excerpting, and does not write OpenCode's main-session compaction events into the Sentry main transcript.

## Request budget and execution

- Messages follow norma's per-content-block UTF-8 byte estimate with its 4/3 margin, and additionally account for the system prompt, tool schemas, and message framing overhead. The estimate is not an exact model token count.
- Side-question output is capped at 8192 tokens by default, and never exceeds the output limit already set in the main configuration. The service environment variable `SENTRY_BTW_MAX_OUTPUT_TOKENS` can set a limit of 256–32768; it does not modify the product's default model or the main task's parameters.
- The input budget is the context window minus the output limit and a safety margin; an unknown window uses the platform default of 200K. The safety margin is 5% of the window, with a minimum of 128 and a maximum of 8192 tokens.
- Successful exchanges are loaded by ascending ordinal, up to 20 per batch. At most 20 exchanges are kept verbatim, with a token budget of at most 1/4 of the input budget and no more than 16K.
- Exchanges over the limit are folded into the rolling summary. The summary carries its historical source and context time; a historical assistant answer is not equivalent to new tool evidence, and on conflict the latest main snapshot takes precedence.
- When the main context is still too long, only the old messages in the copy are summarized, keeping at most 8K tokens of recent content; the cut point never splits a tool call from its result. An oversized single group is summarized as a whole.
- Summary input is chunked in a UTF-8-safe way against the actual remaining window, with a 2048-token output limit; an empty summary, truncation, a tool call, or exceeding the summary budget are all not written to the cache. A single side-question makes at most 12 summary calls and is subject to the same 120-second timeout; reaching the limit fails explicitly rather than looping forever.
- If the model first returns a context-overflow error before any text or tool call has been emitted, it retries at most once after further reduction; if the estimated size does not shrink, recovery stops immediately. Other model errors and partial streamed output do not trigger this recovery.
- All usage obtained — including summary, failed-attempt, and cancellation usage — is accumulated into the same side-question request. When the provider returns no usage, only zero can be recorded; an estimate must not be passed off as actual usage.

## Persistence and UI

`side_question_sessions.memory` stores the summary of old exchanges, the covered ordinal, and the main-context summary cached by snapshot identity. `side_question_requests.context_info` stores the preparation phase, the actual number of replayed groups, summary usage, and the budget estimate.

The summary is saved only while the original request is still running and the clear version matches; a clear also wipes the cache, and a late write does not restore cleared data. A new snapshot does not reuse an old snapshot's summary. The summary field is saved with v3 task archives; when restoring an old v3 that is missing the field, an empty object is filled in, and v1/v2 remain compatible.

The POST admits and returns the request first, with preparation and compaction running in the background without holding an admission lock or a database transaction. SSE/history show the preparation, exchange assembly, copy compaction, and answer phases; a compaction failure is saved as the terminal failure state of that side-question request. The frontend keeps the error and restores the draft of the failed question, does not cover the input box with a floating notification, and history polling no longer clears the submission error.
