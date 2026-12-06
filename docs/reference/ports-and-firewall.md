---
title: "Ports and firewall"
description: "Every port a chalkos node listens on, who needs to reach it, and how the firewall treats it"
---

# Ports and firewall

This page is for operators who set up a network firewall in front of the nodes or read a node's
nftables rules. It lists the ports a chalkos node accepts connections on, the ports its services
listen on locally, the nftables tables on a node and the connections a node makes.
[Networking](../how-it-works/node/networking.md) explains the network design, and
[Security model](../how-it-works/node/security.md) what each listener trusts.

The tables below hold what every image has. An image's flavor and extensions open further ports
with NixOS's `networking.firewall` options or tables of their own, and their documentation lists
them.

## Open ports

On an image whose flavor and extensions open no more ports, the firewall accepts new connections
on this port alone.

| Port | Protocol | Service | Nodes | Connects to it |
| --- | --- | --- | --- | --- |
| 50000 | TCP | chalkd's node API, mutual TLS | every node, the installer too | chalkctl and chalklab; nodes whose flavor renews node certificates through another node of the cluster |

## Listeners the firewall keeps closed

These services listen on a loopback address. They are reachable from the node itself.

| Port | Protocol | Service | Address | Nodes |
| --- | --- | --- | --- | --- |
| 53 | UDP and TCP | systemd-resolved's stub resolver, which the node's own name lookups use | `127.0.0.53` and `127.0.0.54` | every node |
| 323 | UDP | chrony's command port, for chronyc | `127.0.0.1` and `::1` | every node |

## What a node does not listen on

A node runs no SSH server, so port 22 is closed, and there are no logins on the console.
[Status, logs and the console](../operate/status-and-logs.md) shows how to debug a node through
the node API. chrony keeps the clock and serves no NTP clients. systemd-resolved answers no LLMNR
or multicast DNS queries, so port 5355 is closed too.

## Firewall tables

The NixOS firewall runs on nftables. chalkos sets `networking.nftables.flushRuleset = false`, so
loading or reloading the firewall replaces its own table and leaves the tables of other services
in place.

| Table | Owner | Contents |
| --- | --- | --- |
| `inet nixos-fw` | NixOS firewall | The input policy: drop, except for the loopback interface, established and related connections, the open ports above, ICMP echo requests, ICMPv6 other than redirects and node information queries, and DHCPv6 replies to link-local addresses. A reverse-path check in prerouting drops packets from a source address the node has no route back to. |

The `input-allow` chain, as NixOS renders it for an image without a flavor:

```text
chain input-allow {
   tcp dport 50000 accept
   meta l4proto . th dport @temp-ports accept
   icmp type echo-request  accept comment "allow ping"
   icmpv6 type != { nd-redirect, 139 } accept comment "Accept all ICMPv6 messages except redirects and node information queries (type 139).  See RFC 4890, section 4.4."
   ip6 daddr fe80::/64 udp dport 546 accept comment "DHCPv6 client"
}
```

A flavor's module adds ports to the chain with `networking.firewall.allowedTCPPorts` and
`allowedUDPPorts`, or loads a table of its own. A table of its own that marks packets for the
chain to accept needs a mark bit no other table of the image uses.

## Connections a node makes

A network firewall in front of the nodes needs to let these through, besides port 50000 between
the nodes and from the operator's machine.

| Destination | Port | Protocol | Purpose |
| --- | --- | --- | --- |
| The registry of an install's or upgrade's image, when the fleet documents name the image in a registry, or the endpoints of its `Mirror` | 443, or the port of the image reference or the endpoint | TCP | chalkd pulling the image, on the installer during `chalkctl install` and on the node during `chalkctl upgrade`. Plain HTTP only when the `Registry` of the host or endpoint sets `spec.insecure`. |
| Time servers of the `TimeSync` document's `spec.servers` | 4460 | TCP | NTS key exchange, for servers with `nts`, the default. |
| Time servers | 123, or the server's `port` | UDP | NTP. |
| DNS resolvers of the node's network | 53 | UDP and TCP | Names of registries and time servers. |
| DHCP servers, when the node's network units use DHCP | 67 | UDP | Addresses. |

[Config kinds](kinds.md) describes the `Mirror`, `Registry` and `TimeSync` documents.

Sources: the firewall rules of `modules/node/chalkd.nix` and `modules/node/base/appliance.nix`,
and the listeners of `pkg/chalkd/daemon`.
