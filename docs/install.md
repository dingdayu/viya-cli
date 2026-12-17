# Install, upgrade, and sign in to viya-cli

This is the user and Agent onboarding guide. The separate [release runbook](release.md) is for maintainers.

## 1. Check what is installed

Check the OS and architecture where the command will actually run. An Agent running on a remote Linux host, WSL, or in a container does not share the Windows host's PATH or SAS profile cache by default.

- Linux: run `command -v viya-cli` and, if found, `viya-cli version -o json`.
- Windows PowerShell: run `Get-Command viya-cli -CommandType Application` and, if found, `viya-cli version -o json`.
- If the JSON version command is unsupported, try `viya-cli --version`. If the executable exists but does not run, treat that as an installation or PATH problem. Do not overwrite it just because the version probe failed. Record the resolved path, platform, and version. Version output identifies a build; it does not verify its origin.

For setup, reuse a working installation. Check for a newer version if requested; replace an existing executable only when installation repair or upgrade is authorized. Keep changes in a user-owned directory and report the full executable path if it is not yet on PATH.

## 2. Install a signed release, or build from a trusted checkout

Start at [viya-cli Releases](https://github.com/dingdayu/viya-cli/releases) and choose an explicit published tag with assets for your platform. Prefer stable releases; install an RC only when the user or project has selected it. The current release automation builds **Linux amd64** only. If no matching public release is listed, there is no signed archive to install for that platform. An Actions artifact or a draft release is not a public release.

### Signed archive (Linux amd64)

The example below uses `gh`, Cosign v3.0.5, and standard Linux shell tools. Obtain missing prerequisites through the user's approved software source; do not skip signature verification. Run the sequence in a fresh staging directory. Replace the example tag with the published tag you selected; the example does not imply that the RC is available.

```bash
(
  set -eu
  tag=v1.0.0-rc.1
  archive="viya-cli_${tag}_linux_amd64.tar.gz"
  gh release download "$tag" --repo dingdayu/viya-cli \
    --pattern "$archive" --pattern "$archive.sha256" --pattern "$archive.sigstore.json"
  cosign verify-blob --bundle "$archive.sigstore.json" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/dingdayu/viya-cli/.github/workflows/release.yml@refs/heads/main" \
    "$archive"
  test "$(sha256sum -- "$archive")" = "$(cat -- "$archive.sha256")"
  tar -xzf "$archive"
  ./viya-cli version -o json
)
```

Stop on any verification failure. Compare the staged version and platform with the selected tag and machine, then install the verified binary in a user-owned bin directory, such as `$HOME/.local/bin` on Linux. Installation and verification do not require Viya credentials.

### Source fallback (including Windows)

Use Go 1.26 or later and an explicitly trusted release tag or reviewed checkout at a known commit from [the project repository](https://github.com/dingdayu/viya-cli). If none is selected, ask which revision to build. Record the source commit; do not silently build a moving branch or describe a local build as a signed release. The current module uses the published `go-viya` v1.1.0. Leave module checksum validation enabled.

From the selected checkout, build in module mode to a staging path, then run the staged executable before copying it to a user-owned bin directory:

```bash
GOWORK=off go build -mod=readonly -o /path/to/staging/viya-cli .
/path/to/staging/viya-cli version -o json
```

For Windows, use a PowerShell child process or restore the original `GOWORK` value after the build:

```powershell
$savedGoWork = $env:GOWORK
try {
    $env:GOWORK = 'off'
    go build -mod=readonly -o C:\path\to\staging\viya-cli.exe .
    if ($LASTEXITCODE -ne 0) { throw 'viya-cli build failed' }
    & C:\path\to\staging\viya-cli.exe version -o json
    if ($LASTEXITCODE -ne 0) { throw 'staged viya-cli did not run' }
} finally {
    $env:GOWORK = $savedGoWork
}
```

Use actual staging paths. A Windows user-owned destination can be under `$env:LOCALAPPDATA\Programs\viya-cli`. A checkout build can report a development version; use the recorded source commit rather than a release label as its provenance. If Go is missing or the required source is unavailable, report the blocker. Do not switch to an unverified binary.

## 3. Upgrade and verify the installed command

Resolve the current executable first, then stage and verify the requested replacement as above. Keep the working executable until the new one is verified; preserve a rollback copy when replacing it. Do not replace a system-managed executable or change system-wide PATH. After installation or upgrade, repeat the path check and `viya-cli version -o json` in the shell or Agent environment that will use it. If an older executable still wins on PATH, report the conflict. If the binary is present but not on PATH, use its absolute path for the checks.

If the user wants the embedded clinical Skill for the current project, run `viya-cli skills install --project` from that project without `--force`.

## 4. Connect to SAS Viya

Install and authentication are separate. The Agent can check readiness, select a confirmed environment, and continue after login. The shipped CLI has `auth status`, not its own interactive login or refresh command.

### Personal login: reuse the SAS profile or hand off once

1. Run `viya-cli auth status -o json` locally to inspect readiness. The result includes machine-readable `reason` and `nextStep` fields for missing configuration, expired tokens, authorization handoff, or remote rejection. When more than one environment is available, get the intended profile from the user or project configuration; do not try profiles in turn. With the target confirmed, run `viya-cli auth status --profile clinical --check -o json`, replacing `clinical` with that profile. The offline `ready` field is not proof that Viya accepts the credentials.
2. If sign-in is required, the user runs the [official SAS CLI](https://documentation.sas.com/api/collections/sasadmincdc/v_078/docsets/calcli/content/calcli.pdf?locale=en) in their own terminal. If the named profile has not been initialized, run `sas-viya --profile clinical profile init` and use the endpoint supplied by the organization. Prefer `loginCode` where supported by the deployment; otherwise use the organization's supported login method. The password-prompt example applies only where permitted:

   ```text
   sas-viya --profile clinical auth loginCode
   sas-viya --profile clinical auth login
   ```

   Choose one of the two commands. For `loginCode`, the user completes browser authorization/MFA and pastes the one-time code into the **official CLI's prompt**, never into Agent chat. The Agent should not run an interactive login in captured shell output, read `.sas/credentials.json`, or ask for passwords, codes, or tokens. If `sas-viya` is missing, use [SAS Support Downloads](https://support.sas.com/downloads/browse.htm?cat=564) or your organization's approved distribution.
3. After the user confirms login, repeat `viya-cli auth status --profile clinical --check -o json` in the same OS/user environment as the login. `remoteVerified: true` confirms the current-user check, not permission for every service. With the same profile, `viya-cli compute contexts --profile clinical -o json` can check read access to the Compute contexts without starting a session. Use `--sas-config-dir` only when the user has identified an approved alternative cache directory.

### Agent/CI without a terminal: inject managed credentials

For unattended execution, have an approved secret manager or runner inject `VIYA_BASE_URL` with either `VIYA_ACCESS_TOKEN` or `VIYA_CLIENT_ID` and `VIYA_CLIENT_SECRET` for a deployment-approved OAuth client. Once the target endpoint is confirmed, use `viya-cli auth status --no-official-cache --check -o json` to check the explicit environment without falling back to a personal cache. Do not put secret values in arguments, source files, shell transcripts, or prompts. Use the organization's trusted CA bundle with `--ca-cert` when required; do not disable TLS verification.

A service identity may not be able to use the current-user endpoint even if it can access the intended service. In that case, report that the identity check could not verify it, and only use an approved read-only service probe against the confirmed endpoint to check the actual capability. On expired or rejected credentials, request renewal through the existing login or secret manager; do not try a different environment or credential source automatically.
