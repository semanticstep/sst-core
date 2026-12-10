# Invalid Repository integrity fixture

This Local Full Repository is intentionally corrupted for `CheckIntegrity` regression tests.

It contains one Dataset and one Commit. After creating the valid Repository, two values were changed directly in BBolt:

1. The Commit message was changed without changing the Commit Hash. This must produce `COMMIT_HASH_MISMATCH`.
2. The `master` Branch was changed to reference a missing Commit. This must produce `BRANCH_INVALID_REFERENCE`.

Do not repair or regenerate `bbolt.db` as part of normal test execution.
