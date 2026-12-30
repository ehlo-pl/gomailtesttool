# Code of Conduct

These rules apply to issues, pull requests, reviews, documentation, and other spaces of the `gomailtesttool` project.

## Our standards

Be respectful and specific. Assume good faith, stay on the technical point, and keep the discussion useful for people who run and test mail systems.

Examples of expected behavior:

- Use welcoming and inclusive language
- Accept constructive review of code, tests, and documentation
- Focus on what is best for the administrators who use these tools
- Credit other people's work

Examples of unacceptable behavior:

- Harassment, insults, or personal attacks
- Publishing credentials, tokens, private keys, production configuration, or other people's mail
- Using the project to send unwanted mail, or to test systems without the owner's permission
- Sexualized language or imagery
- Other conduct that a reasonable person would consider inappropriate in a professional setting

## Contributions

The person who submits a change owns it. That person must:

- Read the full diff and understand what it does
- Be able to explain why the change is correct
- Follow the rules in [AGENTS.md](../AGENTS.md), which apply to people and AI tools alike
- Keep credentials, tokens, private keys, production configuration, and real mail out of commits, issues, pull requests, and AI prompts
- Discard work that is unclear, unfocused, or that the contributor cannot defend

A change that no person has reviewed and can explain is not ready to merge.

If a change alters behavior that users can observe, such as flags, exit codes, output, defaults, or what is sent or deleted, say so in the pull request: what changed, why, and what users have to do. Add it to the changelog and update the documentation.

## AI usage

AI tools may be used for code, tests, documentation, review notes, and similar work. A person remains responsible for every submitted change, and has to understand, review, and test the result.

### Proof

A contribution that used AI must show two things: a human controlled the work, and the change was tested enough for its risk.

Put that evidence in the pull request:

- That AI was used, and for which parts of the work
- What the human reviewed, including any AI output that was rejected or rewritten
- Which tests were run, with the commands and the results

Reviewers may ask the contributor to walk through the change. If that walkthrough cannot be given, the change is incomplete.

### Testing

Testing has to match the change:

- Documentation only: read the updated pages and check the commands and links
- Code: add or update focused tests, and run `go -C src vet ./...` and `go -C src test ./...`
- Build tags, imports, or release files: also build the release variants listed in [AGENTS.md](../AGENTS.md)
- Login, TLS, sending, deleting, or the message queue: also test against a real or local mail server when the behavior can only be shown there. Use test accounts and mailboxes only

Passing CI helps. It does not replace a human review of the diff, and it does not replace tests for the behavior that changed.

### What is not enough

These do not show human control or sufficient testing:

- Submitting AI output without reading it
- Relying on the tool's own claim that the work is correct or tested
- Tests that only show the generated code compiles
- A large mixed change that the contributor cannot walk through

## Security and secrets

Do not report security problems in a public GitHub issue. Report them privately, as described in the [security policy](SECURITY.md).

Before you attach logs or output to a report, remove credentials, tokens, and the names and addresses of real people. Verbose output and result logs can contain addresses and subjects.

## License

This project is licensed under the [MIT License](../LICENSE). Contributions are accepted under that license.

## Scope and enforcement

Maintainers may edit, reject, or remove comments, commits, issues, and pull requests that do not follow this Code of Conduct, and may ban a contributor for repeated or severe violations.

Report a conduct concern to the maintainer privately, at the contact address in the [security policy](SECURITY.md).

## Where to read more

- [README](../README.md): what the tools do and installation
- [Applications](../src/apps/README.md): the companion applications and the rules for them
- [AGENTS.md](../AGENTS.md): how to build, test, and change the code
- [Architecture](../docs/ARCHITECTURE_DIAGRAM.md): packages and data flow
- [Security policy](SECURITY.md): threat model and private vulnerability reporting
