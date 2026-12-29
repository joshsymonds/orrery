# Offline Electron workspace import

After desktop replacement is authorized, close both generations and keep a private backup.
Use the same service origin (no trailing slash) and profile as the original launch. Before
first launch, from the repository root in the development shell with Node 24 run

```sh
parent="${XDG_CONFIG_HOME:-$HOME/.config}"
node scripts/migration/desktop/workspace.mjs "$parent" "$VADA_URL" "${VADA_PROFILE:-default}" plan
node scripts/migration/desktop/workspace.mjs "$parent" "$VADA_URL" "${VADA_PROFILE:-default}" apply
```

Run once per profile. Check the reported window count and revision. Only the workspace app ID changes.
The source stays in place. The destination must be new. If interrupted, inspect and set aside any
incomplete destination before retrying. Verify draft text, pinned tabs, pane opacity and positions
before retiring the original profile. Never open the old client against the new controller.

The import omits Chromium storage, cookies, device identities and pending sends. Settle sends before
switching. Reapply locally stored tint and text preferences as needed. For a test using synthetic
data only run `node --test scripts/migration/desktop/workspace.test.mjs`.
