# exportbearertoken

Acquires an access token with the configured credential and prints it, so it can be used elsewhere, for example as `--bearertoken` in a later run. Offered by msgraph and Gmail.

**The token is a secret.** Anyone who has it has the same access until it expires. Do not paste it into tickets or logs.

## Commands

```bash
gomailtest msgraph exportbearertoken --tenantid "..." --clientid "..." --secret "..."
gomailtest gmail exportbearertoken --credentials sa.json --mailbox user@example.com
```

To keep it out of the console:

```bash
export MSGRAPHBEARERTOKEN="$(gomailtest msgraph exportbearertoken --tenantid "..." --clientid "..." --secret "...")"
```

## Key flags

The action has no flags of its own.

| Protocol | Flags (env) |
|----------|-------------|
| msgraph | `--tenantid`, `--clientid` plus `--secret`, `--pfx` or `--thumbprint` (`MSGRAPH…`); `--output json` prints `{"bearertoken": "..."}` |
| Gmail | `--credentials` or `--oauth` with `--oauth-credentials`, plus `--mailbox`; `--scope` to choose scopes (`GMAIL…`) |

## Protocol differences

- **msgraph** writes no log file, and prints only the token (or the JSON object).
- **Gmail** also prints a `Logging to:` line, so plain command substitution captures more than the token. It writes a row to `_gmailtool_exportbearertoken_<date>.csv` ([location](README.md#log-files)) recording that a token was exported, not the token.
- `--quiet` prints only the token ([details](README.md#quiet-mode)).

## See also

[testauth](testauth.md) · Protocol docs: [msgraph](../protocols/msgraph.md#exportbearertoken--print-access-token), [Gmail](../protocols/gmail.md#exportbearertoken--print-an-access-token)
