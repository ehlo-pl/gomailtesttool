# Code of Conduct

This repository is the maintained 3.5+ line of DKIM Signing Transport Agent for Exchange Server SE. It continues [Pro/dkim-exchange](https://github.com/Pro/dkim-exchange). These rules apply to issues, pull requests, reviews, documentation, and other project spaces.

## Our standards

Be respectful and specific. Assume good faith, stay on the technical point, and keep discussion useful for people who run Exchange.

Examples of expected behavior:

- Use welcoming and inclusive language
- Accept constructive review of code, tests, and documentation
- Focus on what is best for operators of this transport agent
- Credit other people's work, including the original project

Examples of unacceptable behavior:

- Harassment, insults, or personal attacks
- Publishing private keys, production `settings.xml`, credentials, or other secrets
- Sexualized language or imagery
- Other conduct that a reasonable person would consider inappropriate in a professional setting

## Contributions

The person who submits a change owns it. That person must:

- Read the full diff and understand what it does
- Be able to explain why the change is correct for this Exchange transport agent
- Follow the product rules in [AGENTS.md](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/AGENTS.md), including DKIM signing, settings reload, key handling, and installer behavior
- Keep private keys, production settings, credentials, and other secrets out of commits, issues, pull requests, and AI prompts
- Discard work that is unclear, unfocused, or that the contributor cannot defend

A change that no person has reviewed and can explain is not ready to merge.

Please justify a change to application behavior in an Architectural Decision Record under [docs/adr](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/docs/adr/README.md). That includes signing, settings reload, keys, sender trust, install, package verification, and other rules an operator or administrator can observe. Please add the next numbered record, list it in the ADR index, and say what changed, why, which alternatives were considered, and what follows afterwards. A pull request that changes behavior without that record is incomplete. Reviewers may kindly ask for the record before merge.

How to contribute is described in [Contributing](../docs/Contributing.md). Operator documentation starts at [docs/Home.md](../docs/Home.md).

## AI usage

AI tools may be used when contributing to this repository. A person remains responsible for every submitted change.

Using an AI assistant is allowed for code, tests, documentation, review notes, and similar work. The result still has to be understood, reviewed, and tested by a human contributor.

The move from Exchange DKIM Signer 3.4.0 (April 2022, last release of [Pro/dkim-exchange](https://github.com/Pro/dkim-exchange)) to the current 3.5+ line was done in that way. AI tools helped with the migration. A person directed the work, reviewed the result, and tested it before it became the maintained 3.5+ product.

### Human control

The contributor who submits the change owns it. That person must check AI output against the contribution rules above, including the product rules in `AGENTS.md`.

### Proof

A contribution that used AI must show two things: a human controlled the work, and the change was tested enough for its risk.

Put that evidence in the pull request:

- That AI was used, and for which parts of the work
- What the human reviewed, including any AI output that was rejected or rewritten
- Which tests were run, with the commands and the results

Reviewers may ask the contributor to walk through the change. If that walkthrough cannot be given, the change is incomplete.

### Testing

Testing has to match the change:

- Documentation-only changes: read the updated pages and check the commands and links
- Code, test, or project-file changes: build and test with `.\src\build\build.ps1 -Configuration Debug`, or the matching configuration
- Packaging, installer, or release-file changes: run the full `.\src\build\build.ps1`
- Signing, settings reload, keys, sender trust, or install behavior: add or update focused tests, and run the relevant Exchange scenario when the behavior can only be shown on a server

Passing CI helps. It does not replace a human review of the diff, and it does not replace tests for the behavior that changed.

### What is not enough

These do not show human control or sufficient testing:

- Submitting AI output without reading it
- Relying on the tool's own claim that the work is correct or tested
- Tests that only show the generated code compiles
- A large mixed change that the contributor cannot walk through

## Security and secrets

Do not report security issues in a public GitHub issue or discussion. Use the private advisory process in the [security policy](SECURITY.md).

Do not attach private keys, production configuration, or credentials to a report, a pull request, or an AI prompt. The repository test key is test-only.

## License

This project is licensed under the GNU Lesser General Public License, with the additional permission in [LICENSE](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/LICENSE). Contributions are accepted under that license.

## Scope and enforcement

Maintainers may edit, reject, or remove comments, commits, issues, and pull requests that do not follow this Code of Conduct, and may ban a contributor for repeated or severe violations.

GitHub issues are currently disabled on this repository. Report a conduct concern to the maintainers through a pull request comment or another private channel they have given you. Report a vulnerability through the [security policy](SECURITY.md).

## Where to read more

- [README](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/README.md) — product status, requirements, and repository structure
- [Contributing](../docs/Contributing.md) — how to build, debug, and propose a change
- [Documentation](../docs/Home.md) — installation, configuration, and the signing-domain lifecycle
- [Architectural Decision Records](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/docs/adr/README.md) — why lasting product behavior is the way it is
- [Security policy](SECURITY.md) — supported versions and private vulnerability reporting
- [License](https://github.com/ehlo-pl/DkimSigner-exchange-transportagent/blob/main/LICENSE) — LGPL terms
