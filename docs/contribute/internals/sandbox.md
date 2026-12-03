---
title: "chalkd's sandbox"
description: "The systemd sandbox of chalkd.service, what it leaves out and why"
---

# chalkd's sandbox

[A node runs its image from a read-only store](../../how-it-works/node/architecture.md#a-node-runs-its-image-from-a-read-only-store) explains why chalkd runs as root; this page lists the sandbox its unit keeps.

## What the unit leaves out

The unit `chalkd.service` is declared in `modules/node/chalkd.nix`. chalkd mounts volumes the host
must see and sets the hostname, so the unit has no file system or hostname namespace. `ProtectKernelLogs` stays off too: systemd would give chalkd a mount namespace for it,
and chalkd's mounts would not reach the host.

## What the unit keeps

- `RestrictAddressFamilies` allows only the socket families chalkd uses: Unix, IPv4, IPv6,
  netlink, the kernel crypto API (`AF_ALG`, for cryptsetup and systemd-cryptenroll) and packet
  sockets (`AF_PACKET`, for the gratuitous ARP of a VIP).
- `NoNewPrivileges` forbids new privileges.
- `SystemCallArchitectures=native` fixes the system call architecture.
- `ProtectClock` protects the clock, and `LockPersonality` and `RestrictRealtime` are on.

`Restart=always` with no start limit (`startLimitIntervalSec = 0`) restarts chalkd whenever it
stops.

## Hook units

chalkd runs each call of a hook program as a transient unit,
`chalkos-hook-<hook>-<call ID>-<random>.service`, through `systemd-run --pipe --wait`. The caller
may choose the call ID, so the random part keeps two calls of one ID in units of their own.
`pkg/hook/runner` builds the command line:

- `--expand-environment=no` keeps systemd from expanding `$` in the program's arguments, so a
  shell command such as `v=ready; printf '%s' "${v}"` reaches the shell as written.

- The unit gets the properties of `command.Hardened`, which every unit that runs an image's
  programs shares, then the floor of every hook unit (`runner.Floor`), then the hook's own sandbox
  settings from the image's `hooks.json`. A setting is a string, a number, a bool (`yes` or `no`)
  or a list of strings joined by spaces.
- `RuntimeMaxSec` is the hook's timeout, or less when the caller's deadline comes first. A caller
  that gives up stops the unit at once.
- The environment holds `CHALKOS_CALL_ID`, `CHALKOS_FLAVOR`, `CHALKOS_HOOK`, `CHALKOS_RUN`,
  `CHALKOS_STEP` and `CHALKOS_ATTEMPT`.
- chalkd writes the `ProgramRequest` to standard input and reads at most 1 MiB of standard output.
  More fails the call.
- A staged call mounts the store of the image in the inactive slot as the unit's `/nix/store` and
  runs the program from it, as a staged command fact does. A staged built-in hook runs that
  image's own chalkd as `chalkd hooks run --flavor <flavor>`, in a unit with the same floor.

The floor gives a hook no capabilities, no devices, a private `/tmp`, and STATE hidden behind an
empty read-only tmpfs. A hook that needs more declares it in its sandbox, which comes after the
floor:

| To get | The hook's sandbox sets |
| --- | --- |
| a capability | `CapabilityBoundingSet = [ "CAP_NET_RAW" ]`: the floor's empty assignment resets the set, and later assignments add to it |
| a device | `DevicePolicy = "auto"` or `DeviceAllow`; the later `DevicePolicy` replaces the floor's |
| the host's `/tmp` | `PrivateTmp = false` |
| files of STATE | `BindReadOnlyPaths = [ "/state/acmedb" ]`, or `BindPaths` to write them; systemd binds them into the tmpfs |

STATE is hidden by a tmpfs rather than `InaccessiblePaths=`, because systemd cannot bind a path
below an `InaccessiblePaths=` path.

## Logs of hooks and command facts

A unit started with `--pipe` sends its standard error through a pipe to chalkd, and systemd puts
none of it in the journal, so the unit's `LogExtraFields=` would tag nothing. chalkd writes what a
program writes there to the journal itself, through the journal's native protocol. A built-in hook
logs through its call's logger, `hook.Call.Log`, which writes the same JSON lines to the same
place.

A hook's log may hold a credential that chalkd learns only from the hook's answer, so chalkd holds
a call's standard error in `runner.Log` until the hook has answered, up to 1 MiB. Past that it
drops the rest, together with the line the bound cuts in two, and ends the log with a line that
says how many bytes it dropped. Once the hook has answered, `Log.Lines` turns the log into entries:

1. It replaces every credential value in the whole log with `<redacted credential>`: each value
   of an argument or a fact that the hook's schema marks as a credential, and each line of a
   value that holds a newline. Masking the log before it is split into lines catches a
   credential that holds a newline, such as a private key.
2. It splits the log into lines.
3. It decodes a line that is JSON, masks every string in it again, keys and nested objects and
   lists too, and encodes it again. A credential that JSON escapes, such as one with a quote, is
   caught once it is decoded.
4. A line that slog's JSON handler wrote becomes an entry with the priority of its `level`, the
   `msg` as its message and a field for each other attribute, named in upper case. An attribute
   named like a field that the journal or chalkd sets, such as `message`, `priority`, a `SYSLOG_`
   or a `CHALKOS_` field, gets the prefix `X_`, so a hook cannot forge one. Any other line is a
   message of priority info.
5. It cuts the message and each field at 4 KiB, never inside a UTF-8 character, after turning
   bytes that are not UTF-8 into U+FFFD, and ends a cut one in ` [cut]`. The cut comes after the
   masking, so no credential is cut in two.

chalkd writes at most 2000 entries of a call, with a notice for the rest. A hook that declares
credential facts and answers without facts, or gives no answer at all, may have logged a
credential chalkd cannot know. chalkd withholds its log and writes one line in its place:

```text
leader-transfer: its log is withheld: it declares credential facts and gave no answer
```

A hook's entries carry `SYSLOG_IDENTIFIER=chalkos-hook` and the fields `CHALKOS_CALL_ID`,
`CHALKOS_FLAVOR`, `CHALKOS_HOOK`, `CHALKOS_METHOD` and `CHALKOS_ATTEMPT`. Each message starts with
the hook and the attempt, and the last entry of a call says what the hook answered, or why it
failed:

```text
$ journalctl CHALKOS_CALL_ID=7f3a91c2
Dec 04 09:41:31 db-1 chalkos-hook[2210]: leader-transfer attempt 3: leader is db-1, transferring to db-2
Dec 04 09:41:31 db-1 chalkos-hook[2210]: leader-transfer attempt 3: issued token=<redacted credential> for replication
Dec 04 09:41:31 db-1 chalkos-hook[2210]: leader-transfer answered RESULT_RETRY: transferring leadership from db-1
```

chalkd writes a call's entries to the journal after the answer, all at the call's end. The
answer's message and the metadata of its reason are masked the same way, and its credential facts
are replaced by `<redacted credential>`. `log_tail`, which a `RESULT_DENIED` carries, and the error
of a failure hold the last 20 of the call's entries, or the withheld line.

Command facts take another path, as they declare no credentials: `runner.Lines` writes each line
to the journal as it comes, cut at 4 KiB in the same way. Their entries carry
`SYSLOG_IDENTIFIER=chalkos-fact` and `CHALKOS_FACT`, and chalkd keeps every line, however fast they
come, also of a fact that succeeds. A fact that reads an
input such as the fallback secret is the exception: chalkd logs only how many bytes it wrote to
standard error. Renderer units send their standard error to the journal under their own unit
(`StandardError=journal`), as they run at boot before chalkd could read a pipe.
