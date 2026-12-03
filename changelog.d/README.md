One file per PR, named after the branch (`changelog.d/no-ticket-foo-bar.md`), holding one user-facing line without a leading `- `, a version or a PR number. Skip it for PRs labelled `no-release`.

The release adds the line to `CHANGELOG.md` under the new version and deletes the file. If no PR has a file, it lists the merged pull request titles instead.
