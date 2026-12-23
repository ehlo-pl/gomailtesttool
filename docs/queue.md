# Message queue

By default every `sendmail` waits for the mail server. With the queue, a message is stored on disk first and delivered in the background. Queued messages survive restarts and mail server outages. The queue currently supports SMTP only.

## Quick start

With the HTTP/MCP server:

```bash
export SERVE_API_KEY="..." SMTPHOST="smtp.example.com" SMTPPORT="25" SMTPFROM="sender@example.com"
gomailtest serve --queue

curl -X POST http://localhost:8080/smtp/sendmail -H "X-API-Key: $SERVE_API_KEY" \
  -d '{"to":["rcpt@example.com"],"subject":"Test","body":"Hello"}'
# 202 {"status":"queued","id":"k3v..."}
```

From the command line:

```bash
gomailtest smtp sendmail --queue --host smtp.example.com --port 25 --from sender@example.com --to rcpt@example.com
```

This stores the message, prints its ID and exits without contacting the server. A running `gomailtest serve --queue` delivers it, or a separate worker:

```bash
gomailtest queue run           # until interrupted
gomailtest queue run --drain   # exit when nothing is left, including waiting retries
```

`queue run` takes the SMTP server and credentials from the same `SMTP*` variables, or `smtp` section of `--config`, as `serve`.

## Which worker delivers a message

Each message records its server as `host:port`, plus the `--address` override if one is used. A worker delivers only messages recorded for its own server, so a message queued for a lab server never goes through production. Workers log a warning at startup about messages for other servers.

TLS mode and credentials are not recorded: those of the worker are used. `--queue` cannot be combined with `--use-mx`.

## Settings

| Flag | Environment variable | Default | Used by |
|------|----------------------|---------|---------|
| `--queue` | `SERVE_QUEUE` / `SMTPQUEUE` | off | `serve` / `smtp sendmail` |
| `--queue-db` | `GOMAILTEST_QUEUE_DB` | `gomailtest/queue.db` in the user configuration directory | all |
| `--queue-workers` | `GOMAILTEST_QUEUE_WORKERS` | `4` | `serve`, `queue run` |
| `--queue-max-age` | `GOMAILTEST_QUEUE_MAX_AGE` | `24h` | `serve`, `queue run` |
| `--queue-retention` | `GOMAILTEST_QUEUE_RETENTION` | `168h` | `serve`, `queue run` |
| `--queue-max` | `SERVE_QUEUE_MAX` | `10000` | `serve` |

The default database location depends on the user account. If `serve` runs under another account than the command line, set `GOMAILTEST_QUEUE_DB` for both. Keep the database on a local disk, not a network share.

## Delivery

Each worker keeps one SMTP connection open, for up to 100 messages or 30 idle seconds. `SMTPRATELIMIT` applies to all workers together. If the mail server limits parallel connections, lower `--queue-workers`.

| Failure | What happens |
|---------|--------------|
| No connection, TLS problem, authentication refused | Messages stay queued and no attempt is counted. The worker pauses 1 second, doubling up to 1 minute |
| Temporary refusal (4xx), or connection lost during a message | Retried after 5 s, 30 s, 2 min, 10 min, then every 30 min |
| Permanent refusal (5xx) | Failed at once |
| Not delivered within `--queue-max-age` | Failed (`expired`) |

If the server refuses one recipient, the whole message fails and nobody receives it. No bounce message is sent.

**A message can arrive twice.** If the connection breaks after the message was transferred but before the server confirmed it, it is sent again, with the same Message-ID. The same applies if the worker is killed at that moment; another worker takes the message over after 6 minutes. A power failure can also repeat the most recent deliveries, but does not lose accepted messages.

"Sent" means that the configured mail server accepted the message, not that it reached the mailbox.

## Checking and managing

```bash
gomailtest queue list [--state queued|sending|sent|failed] [--limit 50]
gomailtest queue show <id>       # queue ID or Message-ID
gomailtest queue retry <id>      # queue a failed message again, or send a waiting one now
gomailtest queue purge --state sent|failed
```

Over HTTP, with `X-API-Key`: `GET /queue` returns the totals and `GET /queue/{id}` one message. MCP clients use the `queue_status` tool. None of them return message content.

Workers write every attempt to `_servetool_smtp-queue_<date>.csv` in the temporary directory (`date` is the start of the worker), except in `--mcp-stdio` mode: `Queue_ID, Status (SENT, RETRY, FAILED), Route, From, To, Subject, Message_ID, Attempts, Queue_Time_ms, Response, Error`.

## Stored data

The database holds the sender, recipients, subject and complete message, **unencrypted**. It never holds credentials. The content is removed when the message is sent; failed messages keep theirs for `queue retry`. Both are deleted after `--queue-retention`.

On Linux and macOS only the owner can read the file. On Windows it inherits the permissions of its folder, so choose a folder that others cannot read.
