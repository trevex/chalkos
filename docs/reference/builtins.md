---
title: "Built-ins"
description: "The change rules, facts, validators, outputs, effects and diagnostics that chalkos's images declare"
---

# Built-ins

This page is for image authors and operators who want to know why a node refused a config,
what a delivery reloads and restarts, or what `chalkctl node diag` runs. It lists the change
rules, facts, validators, outputs, effects and diagnostics that chalkos's own modules declare
for every image. An extension declares more with the [Extension API](extension-api.md), and its
validators, outputs, effects and diagnostics take names other than these.

## Change rules { #change-rules }

A change rule refuses a config that breaks it before the node applies any of it.
[Guard changes with rules and facts](../build/guard-changes.md) describes how rules are written
and where they run. Each table holds a kind's rules: the field a field rule sits on, or `—` for
a kind rule, which sees all of the kind's documents; what the rule guards; what a change it
refuses takes, `refuse`, `reset` or `reinstall`; the CEL expression, which holds for a config
the rule accepts; and the message, or the CEL expression that builds it. An expression too long
for its row follows the table.

### Endpoint { #rules-endpoint }

| Rule | Field | Guards | Takes | Expression | Message |
| --- | --- | --- | --- | --- | --- |
| 1 | — | An Endpoint's host is a DNS name, not an address. | `refuse` | <code>documents&#46;all&#40;n&#44; documents&#91;n&#93;&#46;spec&#46;host &#61;&#61; null &#124;&#124; &#33;documents&#91;n&#93;&#46;spec&#46;host&#46;matches&#40;&#34;&#94;&#91;0&#45;9&#46;&#93;&#43;&#36;&#34;&#41;&#41;</code> | after the table |

Message of rule 1:

```text
documents.filter(n, documents[n].spec.host != null && documents[n].spec.host.matches("^[0-9.]+$")).map(n, "Endpoint " + n + ": host " + documents[n].spec.host + " is an address; list it in spec.addresses").join("; ")
```

### Registry { #rules-registry }

| Rule | Field | Guards | Takes | Expression | Message |
| --- | --- | --- | --- | --- | --- |
| 1 | — | A Registry gives username and password together, or neither. | `refuse` | `documents.all(n, (documents[n].spec.username == null) == (documents[n].spec.password == null))` | after the table |
| 2 | — | A Registry's ca is cluster or PEM certificates. | `refuse` | after the table | after the table |

Message of rule 1:

```text
documents.filter(n, (documents[n].spec.username == null) != (documents[n].spec.password == null)).map(n, "Registry " + n).join(", ") + ": give username and password together, or neither to pull anonymously"
```

Expression of rule 2:

```text
documents.all(n, documents[n].spec.ca == null || documents[n].spec.ca == "cluster" || documents[n].spec.ca.contains("-----BEGIN CERTIFICATE-----"))
```

Message of rule 2:

```text
documents.filter(n, documents[n].spec.ca != null && documents[n].spec.ca != "cluster" && !documents[n].spec.ca.contains("-----BEGIN CERTIFICATE-----")).map(n, "Registry " + n + ": ca is " + documents[n].spec.ca).join(", ") + "; give cluster, or the PEM certificates that verify the host"
```

### SystemDisk { #rules-systemdisk }

| Rule | Field | Guards | Takes | Expression | Message |
| --- | --- | --- | --- | --- | --- |
| 1 | — | VAR keeps its format, encryption and size; a larger VAR, or one that fills the disk, is accepted. | `reinstall` | after the table | after the table |

Expression of rule 1:

```text
facts.recorded == null || !("var" in facts.recorded.volumes) || size(documents) != 1 || cel.bind(sd, documents.map(n, documents[n].spec)[0], cel.bind(r, facts.recorded.volumes["var"], size([r.format != "ext4" ? "format ext4 instead of " + (r.format == "" ? "none" : r.format) : "",
 ((sd.var.encryption.mode != null ? sd.var.encryption.mode : sd.encryption.mode) != r.encryption ? "encryption " + (sd.var.encryption.mode != null ? sd.var.encryption.mode : sd.encryption.mode) + " instead of " + r.encryption : ""),
 ((sd.var.size == null ? "" : sd.var.size) == r.size || (sd.var.size == null ? "" : sd.var.size) == "" ? "" : r.size == "" ? "size " + (sd.var.size == null ? "" : sd.var.size) + " instead of filling its disk" : bytes((sd.var.size == null ? "" : sd.var.size)) < bytes(r.size) ? "smaller: " + (sd.var.size == null ? "" : sd.var.size) + " instead of " + r.size : "")].filter(x, x != "")) == 0))
```

Message of rule 1:

```text
cel.bind(sd, documents.map(n, documents[n].spec)[0], cel.bind(r, facts.recorded.volumes["var"], "VAR: " + [r.format != "ext4" ? "format ext4 instead of " + (r.format == "" ? "none" : r.format) : "",
 ((sd.var.encryption.mode != null ? sd.var.encryption.mode : sd.encryption.mode) != r.encryption ? "encryption " + (sd.var.encryption.mode != null ? sd.var.encryption.mode : sd.encryption.mode) + " instead of " + r.encryption : ""),
 ((sd.var.size == null ? "" : sd.var.size) == r.size || (sd.var.size == null ? "" : sd.var.size) == "" ? "" : r.size == "" ? "size " + (sd.var.size == null ? "" : sd.var.size) + " instead of filling its disk" : bytes((sd.var.size == null ? "" : sd.var.size)) < bytes(r.size) ? "smaller: " + (sd.var.size == null ? "" : sd.var.size) + " instead of " + r.size : "")].filter(x, x != "").join("; ") + "; only a reinstall of " + node.name + " carries it out"))
```

### Volume { #rules-volume }

| Rule | Field | Guards | Takes | Expression | Message |
| --- | --- | --- | --- | --- | --- |
| 1 | — | A volume stays on the disk it was created on: the system disk or a disk of its own. | `reinstall` | after the table | after the table |
| 2 | — | A disk reference that differs from the one the volume's disk was pinned by finds that disk. | `reinstall` | after the table | after the table |
| 3 | — | A disk reference that differs from the one the volume's disk was pinned by resolves. | `refuse` | after the table | after the table |
| 4 | — | A volume keeps its format and encryption, also the encryption it inherits from the SystemDisk, and does not shrink or take a fixed size where it filled its disk. | `reset` | after the table | after the table |
| 5 | — | The pinned disk of a volume that the config creates or changes is plugged in. | `refuse` | after the table | after the table |
| 6 | — | No volume the machine records is left out of the config. | `reinstall` | <code>facts&#46;recorded &#61;&#61; null &#124;&#124; facts&#46;recorded&#46;volumes&#46;all&#40;n&#44; n &#61;&#61; &#34;var&#34; &#124;&#124; n in documents&#41;</code> | after the table |
| 7 | — | A new TPM2-encrypted volume, on a node with a fallback, comes with the fallback secret. | `refuse` | after the table | after the table |
| 8 | — | The fallback secret that comes with a new TPM2-encrypted volume opens the node's fallback keyslot. | `refuse` | after the table | the fallback secret does not match the node's existing fallback keyslot |

Expression of rule 1:

```text
facts.recorded == null || documents.all(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, !(r != null && (v.disk == null ? "system" : n) != r.disk)))))
```

Message of rule 1:

```text
documents.filter(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, r != null && (v.disk == null ? "system" : n) != r.disk)))).map(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, "Volume " + n + ": disk " + (v.disk == null ? "system" : n) + " instead of " + r.disk + "; only a reinstall of " + node.name + " carries it out")))).join("; ")
```

Expression of rule 2:

```text
facts.recorded == null || documents.all(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error == "" && !facts.disks[n].same)))))
```

Message of rule 2:

```text
documents.filter(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error == "" && !facts.disks[n].same)))).map(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, "Volume " + n + ": disk reference " + facts.disks[n].ref + " resolves to " + facts.disks[n].found + ", but the volume lives on " + facts.disks[n].identity + "; only a reinstall of " + node.name + " carries it out")))).join("; ")
```

Expression of rule 3:

```text
facts.recorded == null || documents.all(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error != "")))))
```

Message of rule 3:

```text
documents.filter(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error != "")))).map(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, "Volume " + n + ": disk reference " + facts.disks[n].ref + " cannot be resolved: " + facts.disks[n].error + "; "
+ (facts.disks[n].errorKind == "noDisk" ? "fix the disk reference or plug in the disk it names"
  : facts.disks[n].errorKind == "listDisks" ? "try again once the node can list its disks"
  : "fix the disk reference")
)))).join("; ")
```

Expression of rule 4:

```text
facts.recorded == null || documents.all(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, !(r != null && (v.disk == null ? "system" : n) == r.disk && !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error == "" && !facts.disks[n].same) && !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error != "") && size([(v.format == "raw" ? "" : v.format) != r.format ? "format " + ((v.format == "raw" ? "" : v.format) == "" ? "raw" : (v.format == "raw" ? "" : v.format)) + " instead of " + (r.format == "" ? "raw" : r.format) : "",
 ((v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) != r.encryption ? "encryption " + (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) + " instead of " + r.encryption : ""),
 ((v.size == null ? "" : v.size) == r.size || (v.size == null ? "" : v.size) == "" ? "" : r.size == "" ? "size " + (v.size == null ? "" : v.size) + " instead of filling its disk" : bytes((v.size == null ? "" : v.size)) < bytes(r.size) ? "smaller: " + (v.size == null ? "" : v.size) + " instead of " + r.size : "")].filter(x, x != "")) > 0)))))
```

Message of rule 4:

```text
documents.filter(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, r != null && (v.disk == null ? "system" : n) == r.disk && !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error == "" && !facts.disks[n].same) && !(v.disk != null && n in facts.disks && facts.disks[n].changed && facts.disks[n].error != "") && size([(v.format == "raw" ? "" : v.format) != r.format ? "format " + ((v.format == "raw" ? "" : v.format) == "" ? "raw" : (v.format == "raw" ? "" : v.format)) + " instead of " + (r.format == "" ? "raw" : r.format) : "",
 ((v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) != r.encryption ? "encryption " + (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) + " instead of " + r.encryption : ""),
 ((v.size == null ? "" : v.size) == r.size || (v.size == null ? "" : v.size) == "" ? "" : r.size == "" ? "size " + (v.size == null ? "" : v.size) + " instead of filling its disk" : bytes((v.size == null ? "" : v.size)) < bytes(r.size) ? "smaller: " + (v.size == null ? "" : v.size) + " instead of " + r.size : "")].filter(x, x != "")) > 0)))).map(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, "Volume " + n + ": " + [(v.format == "raw" ? "" : v.format) != r.format ? "format " + ((v.format == "raw" ? "" : v.format) == "" ? "raw" : (v.format == "raw" ? "" : v.format)) + " instead of " + (r.format == "" ? "raw" : r.format) : "",
 ((v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) != r.encryption ? "encryption " + (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) + " instead of " + r.encryption : ""),
 ((v.size == null ? "" : v.size) == r.size || (v.size == null ? "" : v.size) == "" ? "" : r.size == "" ? "size " + (v.size == null ? "" : v.size) + " instead of filling its disk" : bytes((v.size == null ? "" : v.size)) < bytes(r.size) ? "smaller: " + (v.size == null ? "" : v.size) + " instead of " + r.size : "")].filter(x, x != "").join("; ") + "; reset it with chalkctl storage reset " + node.name + " " + n)))).join("; ")
```

Expression of rule 5:

```text
facts.recorded == null || documents.all(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, !(v.disk != null && n in facts.disks && facts.disks[n].pinned && !facts.disks[n].present && (r == null || (v.format == "raw" ? "" : v.format) != r.format || (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) != r.encryption || ((v.size == null ? "" : v.size) != r.size && !(isSize((v.size == null ? "" : v.size)) && isSize(r.size) && bytes((v.size == null ? "" : v.size)) == bytes(r.size))) || (v.mountPoint == null ? "" : v.mountPoint) != r.mountPoint))))))
```

Message of rule 5:

```text
documents.filter(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, v.disk != null && n in facts.disks && facts.disks[n].pinned && !facts.disks[n].present && (r == null || (v.format == "raw" ? "" : v.format) != r.format || (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) != r.encryption || ((v.size == null ? "" : v.size) != r.size && !(isSize((v.size == null ? "" : v.size)) && isSize(r.size) && bytes((v.size == null ? "" : v.size)) == bytes(r.size))) || (v.mountPoint == null ? "" : v.mountPoint) != r.mountPoint))))).map(n, cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, facts.disks[n].presentError != ""
  ? "Volume " + n + ": the node cannot find its disk " + n + ": " + facts.disks[n].presentError + "; try again once it can"
  : "Volume " + n + ": its disk " + n + " (" + facts.disks[n].identity + ") is not plugged in; plug it in"
)))).join("; ")
```

Message of rule 6:

```text
facts.recorded.volumes.filter(n, n != "var" && !(n in documents)).map(n, n in oldDocuments
  ? "Volume " + n + ": the config removes it; only a reinstall of " + node.name + " removes a volume"
  : "Volume " + n + ": an earlier config of this image or another added it, with an upgrade or chalkctl config apply --staged, and it stays on the node; name it in this config too; only a reinstall of " + node.name + " removes it").join("; ")
```

Expression of rule 7:

```text
facts.recorded == null || config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0].encryption.fallback == "none" || size(documents.filter(n, !(n in facts.recorded.volumes) && cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) == "tpm2"))))) == 0 || facts.fallback.sent
```

Message of rule 7:

```text
"Volume " + documents.filter(n, !(n in facts.recorded.volumes) && cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) == "tpm2"))))[0] + " is encrypted and the node's fallback is " + config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0].encryption.fallback + ", but no fallback secret was sent"
```

Expression of rule 8:

```text
facts.recorded == null || config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0].encryption.fallback == "none" || size(documents.filter(n, !(n in facts.recorded.volumes) && cel.bind(v, documents[n].spec, cel.bind(sd, config["storage.chalkos.dev/v1alpha1"].SystemDisk.map(k, config["storage.chalkos.dev/v1alpha1"].SystemDisk[k].spec)[0], cel.bind(r, n in facts.recorded.volumes ? facts.recorded.volumes[n] : null, (v.encryption.mode != null ? v.encryption.mode : sd.encryption.mode) == "tpm2"))))) == 0 || !facts.fallback.sent || facts.fallback.matches != false
```

## Facts { #facts }

A fact is node state that change rules and the `when` of effects read as `facts.<name>`. A
file fact is the JSON content of a file, and null while the file is missing; a command fact is
the JSON a program prints.

| Fact | Reads | Read by |
| --- | --- | --- |
| `disks`{ #fact-disks } | What `chalkos-storage-facts disks` prints. | The rules of `Volume`. |
| `fallback`{ #fact-fallback } | What `chalkos-storage-facts fallback` prints, given the fallback secret. | The rules of `Volume`. |
| `materials`{ #fact-materials } | File `/state/materials/materials.json`. | — |
| `recorded`{ #fact-recorded } | File `/state/storage/storage.json`. | The rules of `SystemDisk` and `Volume`. |

## Validators { #validators }

A validator checks what several documents mean together, which no rule of one kind sees,
after the change rules and before the outputs render. [Validate config with a
program](../build/validate-config.md) describes them. Each table gives the kinds a validator
reads and the command chalkd runs it as.

None.

## Outputs { #outputs }

An output is a set of config files that chalkd renders from the node's documents at every
delivery and boot. [Render config files](../build/render-config.md) describes them. Each table
gives the kinds an output reads, the directory services read its files in, its renderer, and
whether a check runs on the rendered files before a delivery changes anything.

| Output | Inputs | Directory | Renderer | Check |
| --- | --- | --- | --- | --- |
| `chrony`{ #output-chrony } | `TimeSync` | `/run/chalkos/outputs/chrony` | Go template `servers.sources.tmpl` | yes |
| `networkd`{ #output-networkd } | `Link`, `NetDev`, `Network` | `/run/systemd/network` | Command `chalkos-render networkd chalkos-networkd-schemas` | no |

## Effects { #effects }

An effect is what a delivery does to the node's services once it is applied.
[React to changes](../build/react-to-changes.md) describes them and the order chalkd takes them
in. A `when` too long for its row follows the table.

| Effect | Fires when | Does |
| --- | --- | --- |
| `chrony`{ #effect-chrony } | The output `chrony` changed. | Runs `chalkd chrony-reload-sources`. |
| `chrony-dhcp`{ #effect-chrony-dhcp } | The `when` after the table holds, which reads the documents of `TimeSync`. | Restarts `chalkos-chrony-dhcp.service`. |
| `links`{ #effect-links } | The documents of `Link`, or a value of a Secret they reference, changed. | Runs after `networkd` when those effects are due. Restarts `chalkos-links.service`, and starts them when they are stopped. |
| `networkd`{ #effect-networkd } | The output `networkd` changed. | Reloads `systemd-networkd.service`. |

`when` of `chrony-dhcp`:

```text
cel.bind(d, (("time.chalkos.dev/v1alpha1" in config && "TimeSync" in config["time.chalkos.dev/v1alpha1"]) ? config["time.chalkos.dev/v1alpha1"].TimeSync : {}), d.map(n, d[n].spec)) != cel.bind(d, (("time.chalkos.dev/v1alpha1" in oldConfig && "TimeSync" in oldConfig["time.chalkos.dev/v1alpha1"]) ? oldConfig["time.chalkos.dev/v1alpha1"].TimeSync : {}), d.map(n, d[n].spec))
```

## Diagnostics { #diagnostics }

A diagnostic is a read-only command of the image that chalkd runs on the node for a client,
in a transient systemd unit with a sandbox of its own, as
[`chalkctl node diag`](cli/chalkctl_node_diag.md) does. Each table gives what a diagnostic
shows and the command it runs, its parameters, the least client role that runs it and the
capabilities its run gets. A script of several lines follows the table.

| Diagnostic | Does | Parameters | Role | Capabilities |
| --- | --- | --- | --- | --- |
| `addresses`{ #diagnostic-addresses } | The addresses of the node's interfaces, as ip -json address show prints them. Runs `ip -json address show`. | — | reader | — |
| `dns-query`{ #diagnostic-dns-query } | Looks up a name in DNS, through the node's resolver or the server given. Runs `drill {name} {type} @{server}`. | `name`, hostname; `type`, enum of `A`, `AAAA`, `CAA`, `CNAME`, `DS`, `DNSKEY`, `MX`, `NS`, `PTR`, `SOA`, `SRV` or `TXT`, optional; `server`, address, optional | operator | — |
| `ip-rules`{ #diagnostic-ip-rules } | The routing policy rules of one family, as ip -json rule show prints them: which table the kernel looks a packet's route up in, in the order of their priorities. Runs `ip -json -family {family} rule show`. | `family`, enum of `inet` or `inet6`, default `inet` | reader | — |
| `links`{ #diagnostic-links } | The node's network interfaces and their state, as ip -json link show prints them. Runs `ip -json link show`. | — | reader | — |
| `neighbours`{ #diagnostic-neighbours } | The neighbour table of IPv4 ARP and IPv6 neighbour discovery, as ip -json neighbour show prints it. Runs `ip -json neighbour show`. | — | reader | — |
| `nft-ruleset`{ #diagnostic-nft-ruleset } | The node's nftables ruleset, as nft list ruleset prints it. Runs `nft list ruleset`. | — | operator | `CAP_NET_ADMIN` |
| `ping`{ #diagnostic-ping } | Sends ICMP echo requests to an address and prints the replies, for at most 10 seconds. Runs `ping -n -w 10 -c {count} {address}`. | `address`, address; `count`, int from 1 to 10, default `4` | operator | `CAP_NET_RAW` |
| `route-get`{ #diagnostic-route-get } | The route the kernel takes to an address. Runs `ip -json route get {address}`. | `address`, address | reader | — |
| `routes`{ #diagnostic-routes } | The routes of one family in one routing table, as ip -json route show prints them. Runs `ip -json -family {family} route show table {table}`. | `family`, enum of `inet` or `inet6`, default `inet`; `table`, pattern <code>&#94;&#40;main&#124;local&#124;default&#124;all&#124;&#91;0&#45;9&#93;&#43;&#41;&#36;</code>, default `main` | reader | — |
| `tcp-connect`{ #diagnostic-tcp-connect } | Opens a TCP connection to an address and port, closes it again and says whether it connected. Runs `chalkd tcp-connect {address} {port}`. | `address`, address; `port`, int from 1 to 65535 | operator | — |

Sources: the schemas, `facts.json`, `validators.json`, `outputs.json`, `effects.json` and
`diagnostics.json` that an image holds in `/etc/chalkos`, of an image without a flavor, which
the node modules in `modules/node/` declare.
