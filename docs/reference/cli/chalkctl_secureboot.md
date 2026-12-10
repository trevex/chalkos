---
title: "chalkctl secureboot"
description: "Create Secure Boot keys and enrol them in a node's firmware"
---

# chalkctl secureboot

Creates the Secure Boot keys of the machines an operator owns and enrols them in the firmware of a
node in maintenance mode whose firmware is in Setup Mode, without the firmware's setup screen. The
private keys stay on the workstation: chalkctl signs the updates of the firmware's variables, and
the node writes them. See [Enrol Secure Boot keys](../../operate/secure-boot.md).

secureboot enroll needs an admin client file or the secrets file; secureboot new needs no secrets
file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl secureboot new keys
chalkctl secureboot enroll --keys keys --address 192.168.1.50 --insecure --secrets lab.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl secureboot enroll](chalkctl_secureboot_enroll.md): Enrol Secure Boot keys in the firmware of a node in maintenance mode whose firmware is in Setup Mode
- [chalkctl secureboot new](chalkctl_secureboot_new.md): Create Secure Boot keys: PK, KEK and db
