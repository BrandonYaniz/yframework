#!/usr/bin/env bash
# Optional read-only smoke check. Client configuration must live outside repo.
set -eu
: "${YFRAMEWORK_TEST_CLIENT_CNF:?Path to protected MariaDB client option file outside repository required}"
: "${YFRAMEWORK_TEST_DB_NAME:?Dedicated test schema required}"
case "$YFRAMEWORK_TEST_DB_NAME" in yframework_test_*|devframework_test_*) ;; *) echo 'Unsafe test database name' >&2; exit 2;; esac
case "$YFRAMEWORK_TEST_DB_NAME" in *[!A-Za-z0-9_]*) echo 'Unsafe test database name' >&2; exit 2;; esac
[ -r "$YFRAMEWORK_TEST_CLIENT_CNF" ] || { echo 'Client option file unavailable' >&2; exit 2; }
# No credentials on command line; --defaults-file must be first option.
mariadb --defaults-file="$YFRAMEWORK_TEST_CLIENT_CNF" --database="$YFRAMEWORK_TEST_DB_NAME" --batch --skip-column-names -e 'SELECT VERSION(), DATABASE();'
