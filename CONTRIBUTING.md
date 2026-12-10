# Contributing

Thanks for helping. Every change follows the same steps the maintainers use:

1. Open a branch and a pull request against `main`.
2. Run `make check` (it needs Docker, kind, kubectl and make; see the README's *Local dev loop*). The `receipt` CI check also has to pass on the PR.
3. Add a `CHANGELOG.md` entry under a new version that says what changed and names the check that proves it.
4. A maintainer reviews and merges, then tags the release.

For a security issue, don't open a PR or issue. Follow [SECURITY.md](SECURITY.md) instead. Everyone taking part agrees to the [code of conduct](CODE_OF_CONDUCT.md).

By contributing, you agree that your contribution is licensed under the [Apache License 2.0](LICENSE), as section 5 of the license describes.
