# ADR 0049: Bind file approval to the previewed change

- Status: accepted
- Date: 2026-12-28
- Issue: [#274](https://github.com/anesthetised/acplause/issues/274)
- Clarifies decision 3 of [ADR 0003](0003-permissions.md).

## Context

An editor can save a file while a permission request is open. Recomputing
an edit against the new contents can still find a unique match and apply a
change the user never saw. An unconditional overwrite can discard the save.
A failed read also used to let `write_file` show an incomplete preview.

## Decisions

1. Prepare one diff for `write_file`, `edit` and `edit_batch`. Keep the
   original bytes, whether the path existed and the proposed contents for
   one execution attempt. Fail before requesting permission if an existing
   file cannot be read in full within the 5 MiB limit.
2. After approval, open an existing regular file without truncating it.
   Read and compare all bytes with the original through the same descriptor
   used for the write. If the file changed, disappeared or cannot be checked,
   fail the tool without writing. Ask the model to read the file again.
3. Only `write_file` may create a file. Require an absent directory entry
   at preview and exclusive creation at execution. An existing empty file
   and a dangling symlink both occupy the path.
4. Report the previewed diff as applied only after a successful write.
   A retry needs a fresh preview and permission.

## Consequences

An approved overwrite costs an extra bounded read. Byte-identical replacements
pass the comparison. The descriptor keeps a path change between comparison
and truncation from redirecting the write. Another writer can still modify
the open file after comparison, and an I/O failure can leave a partial write.
Creating parent directories can leave empty directories if creation fails.
