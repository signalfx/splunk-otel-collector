# Contributing Guidelines

Thank you for your interest in contributing to our project! Whether it's a bug
report, new feature, question, or additional documentation, we greatly value
feedback and contributions from our community. Read through this document
before submitting any issues or pull requests to ensure we have all the
necessary information to effectively respond to your bug report or
contribution.

In addition to this document, please review our [Code of
Conduct](CODE_OF_CONDUCT.md). For any code of conduct questions or comments
please email oss@splunk.com.

## Reporting Bugs/Feature Requests

We welcome you to use the GitHub issue tracker to report bugs or suggest
features. When filing an issue, please check existing open, or recently closed,
issues to make sure somebody else hasn't already reported the issue. Please try
to include as much information as you can. Details like these are incredibly
useful:

- A reproducible test case or series of steps
- The version of our code being used
- Any modifications you've made relevant to the bug
- Anything unusual about your environment or deployment
- Any known workarounds

When filing an issue, please do *NOT* include:

- Internal identifiers such as JIRA tickets
- Any sensitive information related to your environment, users, etc.

## Documentation

The Splunk Observability documentation is hosted on https://docs.splunk.com/Observability,
which contains all the prescriptive guidance for Splunk Observability products.
Prescriptive guidance consists of step-by-step instructions, conceptual material,
and decision support for customers. Reference documentation and development
documentation is hosted on this repository.

You can send feedback about Splunk Observability docs by clicking the Feedback
button on any of our documentation pages.

## Contributing via Pull Requests

Contributions via Pull Requests (PRs) are much appreciated. Before sending us a
pull request, please ensure that:

1. You are working against the latest source on the `main` branch.
2. You check existing open, and recently merged, pull requests to make sure
   someone else hasn't addressed the problem already.
3. You open an issue to discuss any significant work - we would hate for your
   time to be wasted.
4. You submit PRs that are easy to review and ideally less 500 lines of code.
   Multiple PRs can be submitted for larger contributions.

To send us a pull request, please:

1. Fork the repository.
2. Modify the source; please ensure a single change per PR. If you also
   reformat all the code, it will be hard for us to focus on your change.
3. Ensure local tests pass and add new tests related to the contribution.
4. Commit to your fork using clear commit messages.
5. Send us a pull request, answering any default questions in the pull request
   interface.
6. Pay attention to any automated CI failures reported in the pull request, and
   stay involved in the conversation.

GitHub provides additional documentation on [forking a
repository](https://help.github.com/articles/fork-a-repo/) and [creating a pull
request](https://help.github.com/articles/creating-a-pull-request/).

## AI-assisted contributions

AI assistance is welcome for writing code and drafting PRs. The expectations are the
same as for any contribution: you own the result and can stand behind it.

- You are responsible for understanding every change. Don't leave the first review of
  AI-assisted code to reviewers. Please read, test, and verify it before opening the PR. If
  you can't explain why a change was made, it isn't ready.
- Engage with reviewers directly, in your own words. Don't post AI-generated replies to
  review comments, and don't auto-reply to automated reviewers (e.g. Copilot) — address
  the feedback in the code or respond yourself.
- AI-assisted code must meet the same bar as everything else: follow the coding
  standards, include tests, and be documented.
- Optionally disclose significant AI assistance with an `Assisted-by:` commit message trailer (e.g.
  `Assisted-by: Claude Opus 4.5`). Do NOT use a `Co-authored-by:` trailer as it breaks
  the EasyCLA check and blocks the PR.

## Adding a Changelog Entry

The changelog for this repository is auto-generated from `.yaml` files in the 
`./.chloggen` directory. When contributing changes that affect users, you should 
create a changelog entry by:

1. Create a new changelog entry file using:
   ```bash
   make chlog-new
   ```
   This generates a file based on your current branch (e.g. `./.chloggen/my-branch.yaml`)

1. Fill in all required fields in the new file

1. Run validation to ensure the file is valid:
   ```bash
   make chlog-validate
   ```

1. Commit and push the file with your changes

Alternatively, you can copy the `./.chloggen/TEMPLATE.yaml` or create the file from scratch.

Changelog entries are required for:
- Changes to component behavior
- Configuration changes  
- Changes to default settings
- New component additions

Note: Unlike the upstream OpenTelemetry collector, our CHANGELOG targets the end user, so we don't document Go API changes.

## Finding contributions to work on

Looking at the existing issues is a great way to find something to contribute
on. As our projects, by default, use the default GitHub issue labels
(enhancement/bug/duplicate/help wanted/invalid/question/wontfix), looking at
any 'help wanted' issues is a great place to start.

## Local development

The [Makefile](Makefile) has everything needed to get started. For example, to
build the binary locally run:

```bash
make install-tools # only need to do this once
make otelcol
```

See [baseline collector size checks](docs/baseline-collector.md) for the
diagnostic build and manual verification steps.

Some people make be interested in adding and/or removing components. This can
be accomplished by:

1. Adding or removing components from the import in
   [components.go](https://github.com/signalfx/splunk-otel-collector/blob/main/internal/components/components.go#L18)
2. Adding or removing components from [Get function in components.go](https://github.com/signalfx/splunk-otel-collector/blob/main/internal/components/components.go#L75)
3. Updating tests by adding or removing components from
   [TestDefaultComponents](https://github.com/signalfx/splunk-otel-collector/blob/main/internal/components/components_test.go#L26)
4. Updating [components.md](docs/components.md) (only required if submitting PR to repository)

> :warn: Adding or removing components is not officially supported by Splunk as
> it may change performance characteristics and/or system behavior. Support is
> provided if issues experienced can be reproduced with official builds.

## Licensing

See the [LICENSE](LICENSE) file for our project's licensing. We will ask you to
confirm the licensing of your contribution.

### Contributor License Agreement

Before contributing, you must sign the [Splunk Contributor License Agreement (CLA)](https://www.splunk.com/en_us/form/contributions.html).
