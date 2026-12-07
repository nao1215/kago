# Security policy

## Trust model

Spec files are trusted input. A spec launches the application it names, with the invoking user's privileges, and `shell: true` runs its command through `/bin/sh`. Running a spec is like running a script, so review specs from sources you would not run a script from. kago confines the files a spec writes (fixtures, ready and quit files) to the scenario's working directory; a path that escapes it is a vulnerability.

## Supported versions

Only the latest release of kago gets fixes, including security fixes. Please reproduce an issue on the latest release before reporting it.

## Reporting a vulnerability

Report security issues privately, not through public issues or pull requests.

- Email: [n.chika156@gmail.com](mailto:n.chika156@gmail.com)
- Or use the "Report a vulnerability" button on the repository's Security tab.

Please include:

- the kago version (`kago version`)
- the OS and architecture
- the command you ran and what happened
- a minimal spec that reproduces it, if you have one

## What to expect

kago is maintained by one developer in spare time, so there is no guaranteed response time. I will acknowledge the report, confirm the issue, and fix it in a new release. You will be credited in the release notes unless you prefer to stay anonymous.

## Verifying releases

Release artifacts are signed with cosign and ship with an SBOM and SLSA build provenance. The release workflow verifies them after publishing; to check a download yourself:

```shell
cosign verify-blob --bundle checksums.txt.sigstore.json --certificate-identity "https://github.com/nao1215/kago/.github/workflows/release.yml@refs/tags/<tag>" --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
```

```shell
gh attestation verify kago_<version>_linux_amd64.tar.gz -R nao1215/kago
```
