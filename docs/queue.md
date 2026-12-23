# Message queue

The queue stores messages on disk and delivers them in the background, so that they survive restarts and mail server outages. It works for all `sendmail` commands (SMTP, Microsoft Graph, EWS, Gmail, JMAP) and all `serve` endpoints.

## Modes

| `--queue=` | What happens |
|------------|--------------|
| `auto` (default) | The message is sent at once. It is queued only if the server certainly did not accept it because of a problem that passes |
| `always`, or plain `--queue` | Every message is queued without contacting the server |
| `off` | Nothing is queued |

Write the mode with an equals sign: `--queue=off`. Environment variables and config files take the same values; `true` and `false` stand for `always` and `off`.

`auto` queues a message after:

- an SMTP 4xx reply, HTTP 429 or 503, EWS `ErrorServerBusy`, Gmail rate limits, JMAP `rateLimit` or `serverUnavailable`
- a connection that was refused, timed out or broke before the message was transferred

On the command line, Microsoft Graph and Gmail requests are first repeated as with `--queue=off`; the message is queued only if that does not help.

Everything else is reported as an error: permanent refusals, a wrong login, 401 and 403, certificate errors, unknown host names, other HTTP 5xx codes, invalid messages, and a connection lost after the transfer, because the server may have accepted the message.

**On the command line** a message queued by `auto` is *not delivered yet*. The command prints that together with the queue ID, the error, whether a worker is active, and the command that delivers it. The exit code is **75**. With `--quiet` only the queue ID is printed; `--oneline` and the result log show the status `QUEUED` with the error. If the message cannot be stored either, the original error is reported with exit code 1. `smtp sendmail --use-mx` never queues.

**In `serve`** the answer is `202` with `"status":"queued"`, the ID and the `reason`. While the mail server is known to be overloaded, new messages are queued without trying it.

Queued messages are stored **unencrypted**, see [Stored data](#stored-data). Use `--queue=off` if that is not acceptable.

## Quick start

With the HTTP/MCP server:

```bash
export SERVE_API_KEY="..." SMTPHOST="smtp.example.com" SMTPPORT="25" SMTPFROM="sender@example.com"
gomailtest serve --queue=always

curl -X POST http://localhost:8080/smtp/sendmail -H "X-API-Key: $SERVE_API_KEY" \
  -d '{"to":["rcpt@example.com"],"subject":"Test","body":"Hello"}'
# 202 {"status":"queued","id":"k3v..."}
```

From the command line:

```bash
gomailtest smtp sendmail --queue=always --host smtp.example.com --port 25 --from sender@example.com --to rcpt@example.com
```

The other protocols work the same way, for example `gomailtest msgraph sendmail --queue=always --mailbox sender@example.com --to rcpt@example.com`.

This stores the message, prints its ID and exits without contacting the server. Passwords, secrets and tokens are not needed for it. A running `gomailtest serve` (unless `--queue=off`) delivers it, or a separate worker:

```bash
gomailtest queue run           # until interrupted
gomailtest queue run --drain   # exit when nothing is left, including waiting retries
```

Both deliver for every backend that is configured by the `SMTP*`, `MSGRAPH*`, `EWS*`, `GMAIL*` or `JMAP*` variables, or by the `smtp`, `msgraph`, `ews`, `gmail` and `jmap` sections of `--config`. `serve` has no JMAP endpoint, but `serve` delivers JMAP messages queued on the command line.

Workers run unattended, so interactive sign-ins (`MSGRAPHDELEGATED` without a token, `GMAILOAUTH`) are not supported. A fixed bearer token expires; prefer a client secret, certificate or service account.

## Which worker delivers a message

Each message records its route. A worker delivers only messages with its own route, so a message queued for a lab server never goes through production. Workers log a warning at startup about messages with other routes.

| Protocol | Route | Must match between `sendmail` and the worker |
|----------|-------|------|
| SMTP | `host:port`, with a login `user@host:port` | `--host`, `--port`, `--username`, `--address` |
| Microsoft Graph | `msgraph:mailbox` | `--mailbox` |
| EWS | `ews:user@host:port`, with `--mailbox` followed by `/mailbox` | `--host`, `--port`, `--mailbox`, `--username` (`DOMAIN\user` and `user@domain` are different) |
| Gmail | `gmail:mailbox` | `--mailbox` |
| JMAP | `jmap:user@host:port` | `--host`, `--port`, `--username`, `--address` |

TLS mode and credentials are not recorded: those of the worker are used. `--queue=always` cannot be combined with `--use-mx`.

## Settings

| Flag | Environment variable | Default | Used by |
|------|----------------------|---------|---------|
| `--queue` | `SERVE_QUEUE`; `SMTPQUEUE`, `MSGRAPHQUEUE`, `EWSQUEUE`, `GMAILQUEUE`, `JMAPQUEUE` | `auto` | `serve`; `sendmail` |
| `--queue-db` | `GOMAILTEST_QUEUE_DB` | `gomailtest/queue.db` in the user configuration directory | all |
| `--queue-workers` | `GOMAILTEST_QUEUE_WORKERS` | `4` | `serve`, `queue run` |
| `--queue-max-age` | `GOMAILTEST_QUEUE_MAX_AGE` | `24h` | `serve`, `sendmail` |
| `--queue-retention` | `GOMAILTEST_QUEUE_RETENTION` | `168h` | `serve`, `queue run` |
| `--queue-max` | `SERVE_QUEUE_MAX` | `10000` | `serve` |

The default database location depends on the user account. If `serve` runs under another account than the command line, set `GOMAILTEST_QUEUE_DB` for both. Keep the database on a local disk, not a network share.

## Delivery

`--queue-workers` messages are sent in parallel for each configured backend. An SMTP worker keeps its connection open, for up to 100 messages or 30 idle seconds; `SMTPRATELIMIT` applies to all SMTP workers together and counts messages, not the commands that open a connection. If the server limits parallel connections or requests, lower `--queue-workers`.

A message is submitted as `sendmail` would submit it directly. Only JMAP differs: the complete message is imported, as with `--messageid`, so that its Message-ID is known.

| Failure | What happens |
|---------|--------------|
| Server overloaded or throttling: SMTP 421, 4.3.x or a plain 452, HTTP 429 or 503, EWS `ErrorServerBusy`, JMAP `rateLimit` or `serverUnavailable` | The whole route is paused for 1, 2, 4, 8, then 16 minutes. No attempt is counted |
| No connection, certificate problem | The whole route is paused for 1 second, doubling up to 1024 seconds (17 minutes). No attempt is counted |
| Login or access refused (HTTP 401, 403, 404) | The whole route is paused for 15, 30, then 60 minutes, so that a wrong password does not lock the account. No attempt is counted |
| Other temporary refusal (SMTP 4xx such as greylisting, other HTTP 5xx), or connection lost during a message | Only this message waits: 1, 2, 4, 8, 16, 32, then every 64 minutes |
| Permanent refusal (SMTP 5xx, other HTTP 4xx, EWS or JMAP error) | Failed at once |
| Not delivered within `--queue-max-age` | Failed (`expired`), also if no worker handles the route |

Waits vary by up to 10%. If the server asks for a longer one (`Retry-After`), that is used, up to 64 minutes.

A pause applies to all workers and processes that use the database. When it ends, one worker tries one message. If the server answers, deliveries continue; otherwise the pause doubles. `queue retry <id>` and a successful direct `sendmail` end a pause early, for example after you corrected a password.

Until a worker has delivered its first message over a new connection, the others wait, so a wrong password is tried once and not by every worker.

Messages are not delivered in a fixed order. With `--queue-max-age 0` a message is retried without end.

If an SMTP server refuses one recipient, the whole message fails and nobody receives it. No bounce message is sent.

**A message can arrive twice.** If the connection breaks after the message was transferred but before the server confirmed it, it is sent again. With SMTP, Gmail and JMAP both copies have the same Message-ID; with Graph and EWS the server assigns a new one. The same applies if the worker is killed at that moment; another worker takes the message over after 6 minutes. A power failure can also repeat the most recent deliveries, but does not lose accepted messages. If a delivery cannot be recorded, for example because the disk is full, the worker keeps trying and sends nothing else meanwhile; only if it is stopped before that works can the message be sent again.

"Sent" means that the configured mail server or API accepted the message, not that it reached the mailbox.

## Checking and managing

```bash
gomailtest queue list [--state queued|sending|sent|failed] [--limit 50]
gomailtest queue show <id>       # queue ID or, for SMTP, Gmail and JMAP, Message-ID
gomailtest queue retry <id>      # queue a failed message again, or send a waiting one now, even if its server is paused
gomailtest queue purge --state sent|failed
```

Over HTTP, with `X-API-Key`: `GET /queue` returns the totals, paused routes with the reason and next try, the last failures and the last worker activity; `GET /queue/{id}` returns one message. `GET /health` contains `"queue"`: `ok`, `paused` (a server refuses messages) or `stalled` (no worker was active in the last minute, or the database cannot be used). It always answers 200. MCP clients use the `queue_status` tool. None of them return message content.

Workers write every attempt to `_servetool_queue_<date>.csv` in the temporary directory (`date` is the start of the worker), except in `--mcp-stdio` mode: `Queue_ID, Status (SENT, RETRY, FAILED), Route, From, To, Subject, Message_ID, Attempts, Queue_Time_ms, Response, Error`.

## Repeated requests

A client of `serve` that gets no answer does not know whether its message was accepted. To repeat a request safely, send an `Idempotency-Key` header with a value that is unique for the message, up to 200 characters. The MCP tools and the JSON body take the same value as `idempotencyKey`.

- Same key and same content: the message is not sent again. The answer has the original ID and the current result.
- Same key, other content or endpoint: `422`.
- Keys are forgotten when the message is deleted after `--queue-retention`.
- With `--queue=off` the key is ignored, with a warning in the log. If the queue should be there but its database cannot be opened, requests with a key get `503`.

A message with a key is stored before it is sent, also in `auto` mode.

## Stored data

The database holds the sender, recipients, subject and complete message, **unencrypted**. It never holds credentials. The content is removed when the message is sent; failed messages keep theirs for `queue retry`. Both are deleted after `--queue-retention`.

On Linux and macOS only the owner can read the file. On Windows it inherits the permissions of its folder, so choose a folder that others cannot read.
