#!/usr/bin/env bash
# Safety replacement for the legacy script containing an exposed credential.
# Database/account provisioning is deliberately a maintainer action.
set -eu
printf '%s\n' 'Do not run the old hardcoded-credential script.' \
 'Rotate exposed credentials; provision a dedicated disposable *_test_<suffix> schema and restricted test user through your local DBA.' \
 'See .codex/CONTINUATION/START_HERE.md and CONTINUATION_INSTALL.md. The controller never creates or drops databases.' >&2
exit 2
