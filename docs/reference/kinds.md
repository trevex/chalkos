---
title: "Config kinds"
description: "The fields of the config kinds of chalkos's images, of cluster files and of the lab file"
---

# Config kinds

This page is for operators who write a node's config documents, cluster files or a lab file.
It lists the config kinds that every image accepts, by API group, and the fields of the cluster
documents and the lab file that chalkctl and chalklab read. An image whose modules declare kinds
of their own under [`chalkos.kinds`](extension-api.md#chalkoskinds) accepts those as well.

Every document has an `apiVersion`, a `kind`, a `metadata.name` of lower-case letters, digits,
`-` and `.`, and a `spec`, whose fields the tables list. A field within another is listed by its
whole path, where `<name>` stands for each key of a map and `[]` for each item of a list:
`spec.vip.mode` is the field `mode` of the object `spec.vip`. An object has a row of
its own only when it has a description, may be null or must be set; an object a document leaves
out takes the defaults of its fields. A default that reads "required" means the field must be
set, and `—` means it has no default. A field the tables do not list is refused, except within an
object whose type reads "object, any fields".

## chalkos.dev { #chalkos-dev }

The kinds of `chalkos.dev` set the node's host name and hold the secrets and the endpoints that other documents name.

### Endpoint { #endpoint }

A named address with ports in front of some of a cluster's nodes, through which clients and the cluster's own nodes reach it. Every node of a cluster holds the same Endpoint documents; fields reference one with endpointRef.

`apiVersion: chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own. It has a [change rule](builtins.md#rules-endpoint).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.addresses` | list of IP address | required | The endpoint's addresses. |
| `spec.host` | string or null | `null` | DNS name of the endpoint, in lower case, which URLs and certificates name; health checks keep using the addresses. |
| `spec.ports` | list of object | `[]` | The endpoint's ports by name. Each item is unique within the list by `name`. |
| `spec.ports[].name` | string | required | Name of the port, which an endpointRef names. |
| `spec.ports[].port` | integer from 1 to 65535 | required | TCP port number, from 1 to 65535. |

### Host { #host }

The host name the node sets at boot.

`apiVersion: chalkos.dev/v1alpha1`

A node's config holds at most one.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.hostname` | string or null | `null` | Host name set at boot; null takes the node's name in the cluster files. |

### Secret { #secret }

Secret values that other documents name by reference, such as a Registry's password.

`apiVersion: chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.data` | map of string | required | Secret values by key, which secretRef fields of other documents name. |

## networkd.chalkos.dev { #networkd-chalkos-dev }

The kinds of `networkd.chalkos.dev` are the .link, .netdev and .network files of the image's systemd as documents. Their schemas are generated from that systemd, so they accept the sections and keys it reads.

### Link { #link }

A systemd .link file, which udev applies to the network devices it matches, such as to name them or set their offloads.

`apiVersion: networkd.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own.

Each field of `spec` is a section of the unit: an object, or a list of objects for a
section written more than once. Each key of a section is networkd's key in camelCase and takes
a value, or a list for a key written more than once. The table gives each section and key as
networkd spells it.

| Field | networkd section | Keys |
| --- | --- | --- |
| `spec.energyEfficientEthernet` | EnergyEfficientEthernet | `enable` (Enable), `linkMode` (LinkMode), `txLowPowerIdle` (TxLowPowerIdle), `txLowPowerIdleSec` (TxLowPowerIdleSec) |
| `spec.link` | Link | `advertise` (Advertise), `alias` (Alias), `alternativeName` (AlternativeName), `alternativeNamesPolicy` (AlternativeNamesPolicy), `autoNegotiation` (AutoNegotiation), `autoNegotiationFlowControl` (AutoNegotiationFlowControl), `bitsPerSecond` (BitsPerSecond), `coalescePacketRateHigh` (CoalescePacketRateHigh), `coalescePacketRateLow` (CoalescePacketRateLow), `coalescePacketRateSampleIntervalSec` (CoalescePacketRateSampleIntervalSec), `combinedChannels` (CombinedChannels), `description` (Description), `duplex` (Duplex), `genericReceiveOffload` (GenericReceiveOffload), `genericReceiveOffloadHardware` (GenericReceiveOffloadHardware), `genericReceiveOffloadList` (GenericReceiveOffloadList), `genericReceiveOffloadUDPForwarding` (GenericReceiveOffloadUDPForwarding), `genericSegmentOffloadMaxBytes` (GenericSegmentOffloadMaxBytes), `genericSegmentOffloadMaxSegments` (GenericSegmentOffloadMaxSegments), `genericSegmentationOffload` (GenericSegmentationOffload), `importProperty` (ImportProperty), `irqAffinity` (IRQAffinity), `irqAffinityNUMA` (IRQAffinityNUMA), `irqAffinityPolicy` (IRQAffinityPolicy), `largeReceiveOffload` (LargeReceiveOffload), `macAddress` (MACAddress), `macAddressPolicy` (MACAddressPolicy), `mdi` (MDI), `mtuBytes` (MTUBytes), `nTupleFilter` (NTupleFilter), `name` (Name), `namePolicy` (NamePolicy), `otherChannels` (OtherChannels), `partialGenericSegmentationOffload` (PartialGenericSegmentationOffload), `port` (Port), `property` (Property), `receiveAll` (ReceiveAll), `receiveChecksumOffload` (ReceiveChecksumOffload), `receiveFCS` (ReceiveFCS), `receivePacketSteeringCPUMask` (ReceivePacketSteeringCPUMask), `receiveQueues` (ReceiveQueues), `receiveVLANCTAGFilter` (ReceiveVLANCTAGFilter), `receiveVLANCTAGHardwareAcceleration` (ReceiveVLANCTAGHardwareAcceleration), `rxBufferSize` (RxBufferSize), `rxChannels` (RxChannels), `rxCoalesceHighSec` (RxCoalesceHighSec), `rxCoalesceIrqSec` (RxCoalesceIrqSec), `rxCoalesceLowSec` (RxCoalesceLowSec), `rxCoalesceSec` (RxCoalesceSec), `rxFlowControl` (RxFlowControl), `rxJumboBufferSize` (RxJumboBufferSize), `rxMaxCoalescedFrames` (RxMaxCoalescedFrames), `rxMaxCoalescedHighFrames` (RxMaxCoalescedHighFrames), `rxMaxCoalescedIrqFrames` (RxMaxCoalescedIrqFrames), `rxMaxCoalescedLowFrames` (RxMaxCoalescedLowFrames), `rxMiniBufferSize` (RxMiniBufferSize), `scatterGather` (ScatterGather), `scatterGatherFragmentList` (ScatterGatherFragmentList), `sriovVirtualFunctions` (SR-IOVVirtualFunctions), `statisticsBlockCoalesceSec` (StatisticsBlockCoalesceSec), `tcp6SegmentationOffload` (TCP6SegmentationOffload), `tcpMangleIdSegmentationOffload` (TCPMangleIdSegmentationOffload), `tcpSegmentationOffload` (TCPSegmentationOffload), `tcpecnSegmentationOffload` (TCPECNSegmentationOffload), `transmitChecksumOffload` (TransmitChecksumOffload), `transmitQueueLength` (TransmitQueueLength), `transmitQueues` (TransmitQueues), `transmitVLANCTAGHardwareAcceleration` (TransmitVLANCTAGHardwareAcceleration), `transmitVLANSTAGHardwareAcceleration` (TransmitVLANSTAGHardwareAcceleration), `txBufferSize` (TxBufferSize), `txChannels` (TxChannels), `txCoalesceHighSec` (TxCoalesceHighSec), `txCoalesceIrqSec` (TxCoalesceIrqSec), `txCoalesceLowSec` (TxCoalesceLowSec), `txCoalesceSec` (TxCoalesceSec), `txFlowControl` (TxFlowControl), `txMaxCoalescedFrames` (TxMaxCoalescedFrames), `txMaxCoalescedHighFrames` (TxMaxCoalescedHighFrames), `txMaxCoalescedIrqFrames` (TxMaxCoalescedIrqFrames), `txMaxCoalescedLowFrames` (TxMaxCoalescedLowFrames), `udpSegmentationOffload` (UDPSegmentationOffload), `unsetProperty` (UnsetProperty), `useAdaptiveRxCoalesce` (UseAdaptiveRxCoalesce), `useAdaptiveTxCoalesce` (UseAdaptiveTxCoalesce), `wakeOnLan` (WakeOnLan), `wakeOnLanPassword` (WakeOnLanPassword) |
| `spec.match` | Match | `architecture` (Architecture), `credential` (Credential), `driver` (Driver), `firmware` (Firmware), `host` (Host), `kernelCommandLine` (KernelCommandLine), `kernelVersion` (KernelVersion), `kind` (Kind), `macAddress` (MACAddress), `machineTag` (MachineTag), `originalName` (OriginalName), `path` (Path), `permanentMACAddress` (PermanentMACAddress), `property` (Property), `type` (Type), `version` (Version), `virtualization` (Virtualization) |
| `spec.sriov` | SR-IOV | `linkState` (LinkState), `macAddress` (MACAddress), `macSpoofCheck` (MACSpoofCheck), `qualityOfService` (QualityOfService), `queryReceiveSideScaling` (QueryReceiveSideScaling), `trust` (Trust), `virtualFunction` (VirtualFunction), `vlanId` (VLANId), `vlanProtocol` (VLANProtocol) |

### NetDev { #netdev }

A systemd-networkd .netdev file, which creates a virtual network device, such as a VLAN, a bond or a bridge.

`apiVersion: networkd.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own.

Each field of `spec` is a section of the unit: an object, or a list of objects for a
section written more than once. Each key of a section is networkd's key in camelCase and takes
a value, or a list for a key written more than once. The table gives each section and key as
networkd spells it.

| Field | networkd section | Keys |
| --- | --- | --- |
| `spec.bareUDP` | BareUDP | `destinationPort` (DestinationPort), `etherType` (EtherType), `minSourcePort` (MinSourcePort) |
| `spec.batmanAdvanced` | BatmanAdvanced | `aggregation` (Aggregation), `bridgeLoopAvoidance` (BridgeLoopAvoidance), `distributedArpTable` (DistributedArpTable), `fragmentation` (Fragmentation), `gatewayBandwidthDown` (GatewayBandwidthDown), `gatewayBandwidthUp` (GatewayBandwidthUp), `gatewayBandwithDown` (GatewayBandwithDown), `gatewayBandwithUp` (GatewayBandwithUp), `gatewayMode` (GatewayMode), `hopPenalty` (HopPenalty), `originatorIntervalSec` (OriginatorIntervalSec), `routingAlgorithm` (RoutingAlgorithm) |
| `spec.bond` | Bond | `adActorSystem` (AdActorSystem), `adActorSystemPriority` (AdActorSystemPriority), `adSelect` (AdSelect), `adUserPortKey` (AdUserPortKey), `allSlavesActive` (AllSlavesActive), `arpAllTargets` (ARPAllTargets), `arpIntervalSec` (ARPIntervalSec), `arpMissedMax` (ARPMissedMax), `arpValidate` (ARPValidate), `arpipTargets` (ARPIPTargets), `downDelaySec` (DownDelaySec), `dynamicTransmitLoadBalancing` (DynamicTransmitLoadBalancing), `failOverMACPolicy` (FailOverMACPolicy), `gratuitousARP` (GratuitousARP), `lacpTransmitRate` (LACPTransmitRate), `learnPacketIntervalSec` (LearnPacketIntervalSec), `miiMonitorSec` (MIIMonitorSec), `minLinks` (MinLinks), `mode` (Mode), `packetsPerSlave` (PacketsPerSlave), `peerNotifyDelaySec` (PeerNotifyDelaySec), `primaryReselectPolicy` (PrimaryReselectPolicy), `resendIGMP` (ResendIGMP), `transmitHashPolicy` (TransmitHashPolicy), `upDelaySec` (UpDelaySec) |
| `spec.bridge` | Bridge | `ageingTimeSec` (AgeingTimeSec), `defaultPVID` (DefaultPVID), `fdbMaxLearned` (FDBMaxLearned), `forwardDelaySec` (ForwardDelaySec), `groupForwardMask` (GroupForwardMask), `helloTimeSec` (HelloTimeSec), `linkLocalLearning` (LinkLocalLearning), `maxAgeSec` (MaxAgeSec), `multicastIGMPVersion` (MulticastIGMPVersion), `multicastQuerier` (MulticastQuerier), `multicastSnooping` (MulticastSnooping), `priority` (Priority), `stp` (STP), `vlanFiltering` (VLANFiltering), `vlanProtocol` (VLANProtocol) |
| `spec.fooOverUDP` | FooOverUDP | `encapsulation` (Encapsulation), `local` (Local), `peer` (Peer), `peerPort` (PeerPort), `port` (Port), `protocol` (Protocol) |
| `spec.geneve` | GENEVE | `destinationPort` (DestinationPort), `flowLabel` (FlowLabel), `id` (Id), `inheritInnerProtocol` (InheritInnerProtocol), `ipDoNotFragment` (IPDoNotFragment), `remote` (Remote), `tos` (TOS), `ttl` (TTL), `udp6ZeroCheckSumRx` (UDP6ZeroCheckSumRx), `udp6ZeroCheckSumTx` (UDP6ZeroCheckSumTx), `udp6ZeroChecksumRx` (UDP6ZeroChecksumRx), `udp6ZeroChecksumTx` (UDP6ZeroChecksumTx), `udpChecksum` (UDPChecksum) |
| `spec.hsr` | HSR | `ports` (Ports), `protocol` (Protocol), `supervision` (Supervision) |
| `spec.ipoib` | IPoIB | `ignoreUserspaceMulticastGroups` (IgnoreUserspaceMulticastGroups), `mode` (Mode), `partitionKey` (PartitionKey) |
| `spec.ipvlan` | IPVLAN | `flags` (Flags), `mode` (Mode) |
| `spec.ipvtap` | IPVTAP | `flags` (Flags), `mode` (Mode) |
| `spec.l2tp` | L2TP | `encapsulationType` (EncapsulationType), `local` (Local), `peerTunnelId` (PeerTunnelId), `remote` (Remote), `tunnelId` (TunnelId), `udp6CheckSumRx` (UDP6CheckSumRx), `udp6CheckSumTx` (UDP6CheckSumTx), `udp6ChecksumRx` (UDP6ChecksumRx), `udp6ChecksumTx` (UDP6ChecksumTx), `udpCheckSum` (UDPCheckSum), `udpChecksum` (UDPChecksum), `udpDestinationPort` (UDPDestinationPort), `udpSourcePort` (UDPSourcePort) |
| `spec.l2tpSession` | L2TPSession | `layer2SpecificHeader` (Layer2SpecificHeader), `name` (Name), `peerSessionId` (PeerSessionId), `sessionId` (SessionId) |
| `spec.macsec` | MACsec | `encrypt` (Encrypt), `port` (Port) |
| `spec.macsecReceiveAssociation` | MACsecReceiveAssociation | `activate` (Activate), `key` (Key), `keyFile` (KeyFile), `keyId` (KeyId), `macAddress` (MACAddress), `packetNumber` (PacketNumber), `port` (Port) |
| `spec.macsecReceiveChannel` | MACsecReceiveChannel | `macAddress` (MACAddress), `port` (Port) |
| `spec.macsecTransmitAssociation` | MACsecTransmitAssociation | `activate` (Activate), `key` (Key), `keyFile` (KeyFile), `keyId` (KeyId), `packetNumber` (PacketNumber), `useForEncoding` (UseForEncoding) |
| `spec.macvlan` | MACVLAN | `broadcastMulticastQueueLength` (BroadcastMulticastQueueLength), `broadcastQueueThreshold` (BroadcastQueueThreshold), `mode` (Mode), `sourceMACAddress` (SourceMACAddress) |
| `spec.macvtap` | MACVTAP | `mode` (Mode), `sourceMACAddress` (SourceMACAddress) |
| `spec.match` | Match | `architecture` (Architecture), `credential` (Credential), `firmware` (Firmware), `host` (Host), `kernelCommandLine` (KernelCommandLine), `kernelVersion` (KernelVersion), `machineTag` (MachineTag), `version` (Version), `virtualization` (Virtualization) |
| `spec.netDev` | NetDev | `description` (Description), `kind` (Kind), `macAddress` (MACAddress), `mtuBytes` (MTUBytes), `name` (Name) |
| `spec.peer` | Peer | `macAddress` (MACAddress), `name` (Name) |
| `spec.tap` | Tap | `group` (Group), `keepCarrier` (KeepCarrier), `multiQueue` (MultiQueue), `oneQueue` (OneQueue), `packetInfo` (PacketInfo), `user` (User), `vNetHeader` (VNetHeader) |
| `spec.tun` | Tun | `group` (Group), `keepCarrier` (KeepCarrier), `multiQueue` (MultiQueue), `oneQueue` (OneQueue), `packetInfo` (PacketInfo), `user` (User), `vNetHeader` (VNetHeader) |
| `spec.tunnel` | Tunnel | `allowLocalRemote` (AllowLocalRemote), `assignToLoopback` (AssignToLoopback), `copyDSCP` (CopyDSCP), `discoverPathMTU` (DiscoverPathMTU), `encapsulation` (Encapsulation), `encapsulationLimit` (EncapsulationLimit), `erspanDirection` (ERSPANDirection), `erspanHardwareId` (ERSPANHardwareId), `erspanIndex` (ERSPANIndex), `erspanVersion` (ERSPANVersion), `external` (External), `fooOverUDP` (FooOverUDP), `fouDestinationPort` (FOUDestinationPort), `fouSourcePort` (FOUSourcePort), `ignoreDontFragment` (IgnoreDontFragment), `independent` (Independent), `inputKey` (InputKey), `ipv6FlowLabel` (IPv6FlowLabel), `ipv6RapidDeploymentPrefix` (IPv6RapidDeploymentPrefix), `isatap` (ISATAP), `key` (Key), `local` (Local), `mode` (Mode), `outputKey` (OutputKey), `remote` (Remote), `serializeTunneledPackets` (SerializeTunneledPackets), `tos` (TOS), `ttl` (TTL) |
| `spec.vlan` | VLAN | `egressQOSMaps` (EgressQOSMaps), `gvrp` (GVRP), `id` (Id), `ingressQOSMaps` (IngressQOSMaps), `looseBinding` (LooseBinding), `mvrp` (MVRP), `protocol` (Protocol), `reorderHeader` (ReorderHeader) |
| `spec.vrf` | VRF | `table` (Table), `tableId` (TableId) |
| `spec.vxcan` | VXCAN | `peer` (Peer) |
| `spec.vxlan` | VXLAN | `arpProxy` (ARPProxy), `destinationPort` (DestinationPort), `external` (External), `fdbAgeingSec` (FDBAgeingSec), `flowLabel` (FlowLabel), `genericProtocolExtension` (GenericProtocolExtension), `group` (Group), `groupPolicyExtension` (GroupPolicyExtension), `id` (Id), `independent` (Independent), `ipDoNotFragment` (IPDoNotFragment), `l2MissNotification` (L2MissNotification), `l3MissNotification` (L3MissNotification), `local` (Local), `macLearning` (MacLearning), `maximumFDBEntries` (MaximumFDBEntries), `portRange` (PortRange), `reduceARPProxy` (ReduceARPProxy), `remote` (Remote), `remoteChecksumRx` (RemoteChecksumRx), `remoteChecksumTx` (RemoteChecksumTx), `routeShortCircuit` (RouteShortCircuit), `tos` (TOS), `ttl` (TTL), `udp6ZeroCheckSumRx` (UDP6ZeroCheckSumRx), `udp6ZeroCheckSumTx` (UDP6ZeroCheckSumTx), `udp6ZeroChecksumRx` (UDP6ZeroChecksumRx), `udp6ZeroChecksumTx` (UDP6ZeroChecksumTx), `udpCheckSum` (UDPCheckSum), `udpChecksum` (UDPChecksum), `vni` (VNI), `vniFilter` (VNIFilter) |
| `spec.wireGuard` | WireGuard | `firewallMark` (FirewallMark), `fwMark` (FwMark), `listenPort` (ListenPort), `privateKey` (PrivateKey), `privateKeyFile` (PrivateKeyFile), `routeMetric` (RouteMetric), `routeTable` (RouteTable) |
| `spec.wireGuardPeer` | WireGuardPeer | `allowedIPs` (AllowedIPs), `endpoint` (Endpoint), `persistentKeepalive` (PersistentKeepalive), `presharedKey` (PresharedKey), `presharedKeyFile` (PresharedKeyFile), `publicKey` (PublicKey), `publicKeyFile` (PublicKeyFile), `routeMetric` (RouteMetric), `routeTable` (RouteTable) |
| `spec.wlan` | WLAN | `physicalDevice` (PhysicalDevice), `type` (Type), `wds` (WDS) |
| `spec.xfrm` | Xfrm | `independent` (Independent), `interfaceId` (InterfaceId) |

### Network { #network }

A systemd-networkd .network file, which configures the network devices it matches: their addresses, routes, DHCP and the virtual devices on them.

`apiVersion: networkd.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own.

Each field of `spec` is a section of the unit: an object, or a list of objects for a
section written more than once. Each key of a section is networkd's key in camelCase and takes
a value, or a list for a key written more than once. The table gives each section and key as
networkd spells it.

| Field | networkd section | Keys |
| --- | --- | --- |
| `spec.address` | Address | `addPrefixRoute` (AddPrefixRoute), `address` (Address), `autoJoin` (AutoJoin), `broadcast` (Broadcast), `duplicateAddressDetection` (DuplicateAddressDetection), `homeAddress` (HomeAddress), `label` (Label), `manageTemporaryAddress` (ManageTemporaryAddress), `netLabel` (NetLabel), `nftSet` (NFTSet), `peer` (Peer), `preferredLifetime` (PreferredLifetime), `prefixRoute` (PrefixRoute), `routeMetric` (RouteMetric), `scope` (Scope) |
| `spec.bandMultiQueueing` | BandMultiQueueing | `handle` (Handle), `parent` (Parent) |
| `spec.bfifo` | BFIFO | `handle` (Handle), `limitBytes` (LimitBytes), `parent` (Parent) |
| `spec.bridge` | Bridge | `allowPortToBeRoot` (AllowPortToBeRoot), `cost` (Cost), `fastLeave` (FastLeave), `hairPin` (HairPin), `isolated` (Isolated), `learning` (Learning), `locked` (Locked), `macAuthenticationBypass` (MACAuthenticationBypass), `multicastFlood` (MulticastFlood), `multicastRouter` (MulticastRouter), `multicastToUnicast` (MulticastToUnicast), `neighborSuppression` (NeighborSuppression), `priority` (Priority), `proxyARP` (ProxyARP), `proxyARPWiFi` (ProxyARPWiFi), `unicastFlood` (UnicastFlood), `useBPDU` (UseBPDU), `vlanTunnel` (VLANTunnel) |
| `spec.bridgeFDB` | BridgeFDB | `associatedWith` (AssociatedWith), `destination` (Destination), `macAddress` (MACAddress), `outgoingInterface` (OutgoingInterface), `vlanId` (VLANId), `vni` (VNI) |
| `spec.bridgeMDB` | BridgeMDB | `multicastGroupAddress` (MulticastGroupAddress), `vlanId` (VLANId) |
| `spec.bridgeVLAN` | BridgeVLAN | `egressUntagged` (EgressUntagged), `pvid` (PVID), `vlan` (VLAN) |
| `spec.cake` | CAKE | `ackFilter` (AckFilter), `autoRateIngress` (AutoRateIngress), `bandwidth` (Bandwidth), `compensationMode` (CompensationMode), `firewallMark` (FirewallMark), `flowIsolationMode` (FlowIsolationMode), `handle` (Handle), `mpuBytes` (MPUBytes), `nat` (NAT), `overheadBytes` (OverheadBytes), `parent` (Parent), `priorityQueueingPreset` (PriorityQueueingPreset), `rttSec` (RTTSec), `splitGSO` (SplitGSO), `useRawPacketSize` (UseRawPacketSize), `wash` (Wash) |
| `spec.can` | CAN | `bitRate` (BitRate), `busErrorReporting` (BusErrorReporting), `classicDataLengthCode` (ClassicDataLengthCode), `dataBitRate` (DataBitRate), `dataPhaseBufferSegment1` (DataPhaseBufferSegment1), `dataPhaseBufferSegment2` (DataPhaseBufferSegment2), `dataPropagationSegment` (DataPropagationSegment), `dataSamplePoint` (DataSamplePoint), `dataSyncJumpWidth` (DataSyncJumpWidth), `dataTimeQuantaNSec` (DataTimeQuantaNSec), `fdMode` (FDMode), `fdNonISO` (FDNonISO), `listenOnly` (ListenOnly), `loopback` (Loopback), `oneShot` (OneShot), `phaseBufferSegment1` (PhaseBufferSegment1), `phaseBufferSegment2` (PhaseBufferSegment2), `presumeACK` (PresumeACK), `propagationSegment` (PropagationSegment), `restartSec` (RestartSec), `samplePoint` (SamplePoint), `syncJumpWidth` (SyncJumpWidth), `termination` (Termination), `timeQuantaNSec` (TimeQuantaNSec), `tripleSampling` (TripleSampling) |
| `spec.classfulMultiQueueing` | ClassfulMultiQueueing | `handle` (Handle), `parent` (Parent) |
| `spec.controlledDelay` | ControlledDelay | `ceThresholdSec` (CEThresholdSec), `ecn` (ECN), `handle` (Handle), `intervalSec` (IntervalSec), `packetLimit` (PacketLimit), `parent` (Parent), `targetSec` (TargetSec) |
| `spec.deficitRoundRobinScheduler` | DeficitRoundRobinScheduler | `handle` (Handle), `parent` (Parent) |
| `spec.deficitRoundRobinSchedulerClass` | DeficitRoundRobinSchedulerClass | `classId` (ClassId), `parent` (Parent), `quantumBytes` (QuantumBytes) |
| `spec.dhcp` | DHCP | `anonymize` (Anonymize), `clientIdentifier` (ClientIdentifier), `criticalConnection` (CriticalConnection), `duidRawData` (DUIDRawData), `duidType` (DUIDType), `forceDHCPv6PDOtherInformation` (ForceDHCPv6PDOtherInformation), `hostname` (Hostname), `iaid` (IAID), `listenPort` (ListenPort), `rapidCommit` (RapidCommit), `requestBroadcast` (RequestBroadcast), `routeMetric` (RouteMetric), `routeTable` (RouteTable), `sendHostname` (SendHostname), `useDNS` (UseDNS), `useDomainName` (UseDomainName), `useDomains` (UseDomains), `useHostname` (UseHostname), `useMTU` (UseMTU), `useNTP` (UseNTP), `useRoutes` (UseRoutes), `useTimezone` (UseTimezone), `userClass` (UserClass), `vendorClassIdentifier` (VendorClassIdentifier) |
| `spec.dhcpPrefixDelegation` | DHCPPrefixDelegation | `announce` (Announce), `assign` (Assign), `manageTemporaryAddress` (ManageTemporaryAddress), `netLabel` (NetLabel), `nftSet` (NFTSet), `routeMetric` (RouteMetric), `subnetId` (SubnetId), `token` (Token), `uplinkInterface` (UplinkInterface) |
| `spec.dhcpRelay` | DHCPRelay | `agentAddress` (AgentAddress), `circuitId` (CircuitId), `extraOption` (ExtraOption), `gatewayAddress` (GatewayAddress), `interfacePriority` (InterfacePriority), `virtualSubnetSelection` (VirtualSubnetSelection) |
| `spec.dhcpServer` | DHCPServer | `bindToInterface` (BindToInterface), `bootFilename` (BootFilename), `bootServerAddress` (BootServerAddress), `bootServerName` (BootServerName), `defaultLeaseTimeSec` (DefaultLeaseTimeSec), `dns` (DNS), `domain` (Domain), `emitDNS` (EmitDNS), `emitDomain` (EmitDomain), `emitLPR` (EmitLPR), `emitNTP` (EmitNTP), `emitPOP3` (EmitPOP3), `emitRouter` (EmitRouter), `emitSIP` (EmitSIP), `emitSMTP` (EmitSMTP), `emitTimezone` (EmitTimezone), `ipv6OnlyPreferredSec` (IPv6OnlyPreferredSec), `localLeaseDomain` (LocalLeaseDomain), `lpr` (LPR), `maxLeaseTimeSec` (MaxLeaseTimeSec), `ntp` (NTP), `persistLeases` (PersistLeases), `poolOffset` (PoolOffset), `poolSize` (PoolSize), `pop3` (POP3), `rapidCommit` (RapidCommit), `relayAgentCircuitId` (RelayAgentCircuitId), `relayAgentRemoteId` (RelayAgentRemoteId), `relayTarget` (RelayTarget), `router` (Router), `sendOption` (SendOption), `sendVendorOption` (SendVendorOption), `serverAddress` (ServerAddress), `sip` (SIP), `smtp` (SMTP), `timezone` (Timezone), `uplinkInterface` (UplinkInterface) |
| `spec.dhcpServerStaticLease` | DHCPServerStaticLease | `address` (Address), `hostname` (Hostname), `macAddress` (MACAddress) |
| `spec.dhcpv4` | DHCPv4 | `allowList` (AllowList), `anonymize` (Anonymize), `blackList` (BlackList), `bootp` (BOOTP), `clientIdentifier` (ClientIdentifier), `criticalConnection` (CriticalConnection), `denyList` (DenyList), `duidRawData` (DUIDRawData), `duidType` (DUIDType), `fallbackLeaseLifetimeSec` (FallbackLeaseLifetimeSec), `hostname` (Hostname), `iaid` (IAID), `initialAdvertisedReceiveWindow` (InitialAdvertisedReceiveWindow), `initialCongestionWindow` (InitialCongestionWindow), `ipServiceType` (IPServiceType), `ipv6OnlyMode` (IPv6OnlyMode), `label` (Label), `listenPort` (ListenPort), `maxAttempts` (MaxAttempts), `mudurl` (MUDURL), `netLabel` (NetLabel), `nftSet` (NFTSet), `quickAck` (QuickAck), `rapidCommit` (RapidCommit), `requestAddress` (RequestAddress), `requestBroadcast` (RequestBroadcast), `requestOptions` (RequestOptions), `routeMTUBytes` (RouteMTUBytes), `routeMetric` (RouteMetric), `routeTable` (RouteTable), `routesToDNS` (RoutesToDNS), `routesToNTP` (RoutesToNTP), `sendDecline` (SendDecline), `sendHostname` (SendHostname), `sendOption` (SendOption), `sendRelease` (SendRelease), `sendVendorOption` (SendVendorOption), `serverPort` (ServerPort), `socketPriority` (SocketPriority), `unassignedSubnetPolicy` (UnassignedSubnetPolicy), `use6RD` (Use6RD), `useCaptivePortal` (UseCaptivePortal), `useDNR` (UseDNR), `useDNS` (UseDNS), `useDomainName` (UseDomainName), `useDomains` (UseDomains), `useGateway` (UseGateway), `useHostname` (UseHostname), `useMTU` (UseMTU), `useNTP` (UseNTP), `useRoutes` (UseRoutes), `useSIP` (UseSIP), `useTimezone` (UseTimezone), `userClass` (UserClass), `vendorClassIdentifier` (VendorClassIdentifier) |
| `spec.dhcpv6` | DHCPv6 | `duidRawData` (DUIDRawData), `duidType` (DUIDType), `forceDHCPv6PDOtherInformation` (ForceDHCPv6PDOtherInformation), `hostname` (Hostname), `iaid` (IAID), `mudurl` (MUDURL), `netLabel` (NetLabel), `nftSet` (NFTSet), `prefixDelegationHint` (PrefixDelegationHint), `rapidCommit` (RapidCommit), `requestOptions` (RequestOptions), `routeMetric` (RouteMetric), `routeTable` (RouteTable), `sendHostname` (SendHostname), `sendOption` (SendOption), `sendRelease` (SendRelease), `sendVendorOption` (SendVendorOption), `unassignedSubnetPolicy` (UnassignedSubnetPolicy), `useAddress` (UseAddress), `useCaptivePortal` (UseCaptivePortal), `useDNR` (UseDNR), `useDNS` (UseDNS), `useDelegatedPrefix` (UseDelegatedPrefix), `useDomains` (UseDomains), `useHostname` (UseHostname), `useNTP` (UseNTP), `useSIP` (UseSIP), `userClass` (UserClass), `vendorClass` (VendorClass), `withoutRA` (WithoutRA) |
| `spec.dhcpv6PrefixDelegation` | DHCPv6PrefixDelegation | `announce` (Announce), `assign` (Assign), `manageTemporaryAddress` (ManageTemporaryAddress), `routeMetric` (RouteMetric), `subnetId` (SubnetId), `token` (Token) |
| `spec.enhancedTransmissionSelection` | EnhancedTransmissionSelection | `bands` (Bands), `handle` (Handle), `parent` (Parent), `priorityMap` (PriorityMap), `quantumBytes` (QuantumBytes), `strictBands` (StrictBands) |
| `spec.fairQueueing` | FairQueueing | `buckets` (Buckets), `ceThresholdSec` (CEThresholdSec), `flowLimit` (FlowLimit), `handle` (Handle), `initialQuantum` (InitialQuantum), `initialQuantumBytes` (InitialQuantumBytes), `maximumRate` (MaximumRate), `orphanMask` (OrphanMask), `pacing` (Pacing), `packetLimit` (PacketLimit), `parent` (Parent), `quantum` (Quantum), `quantumBytes` (QuantumBytes) |
| `spec.fairQueueingControlledDelay` | FairQueueingControlledDelay | `ceThresholdSec` (CEThresholdSec), `ecn` (ECN), `flows` (Flows), `handle` (Handle), `intervalSec` (IntervalSec), `memoryLimit` (MemoryLimit), `memoryLimitBytes` (MemoryLimitBytes), `packetLimit` (PacketLimit), `parent` (Parent), `quantum` (Quantum), `quantumBytes` (QuantumBytes), `targetSec` (TargetSec) |
| `spec.flowQueuePIE` | FlowQueuePIE | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.genericRandomEarlyDetection` | GenericRandomEarlyDetection | `defaultVirtualQueue` (DefaultVirtualQueue), `genericRIO` (GenericRIO), `handle` (Handle), `parent` (Parent), `virtualQueues` (VirtualQueues) |
| `spec.heavyHitterFilter` | HeavyHitterFilter | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.hierarchyTokenBucket` | HierarchyTokenBucket | `defaultClass` (DefaultClass), `handle` (Handle), `parent` (Parent), `rateToQuantum` (RateToQuantum) |
| `spec.hierarchyTokenBucketClass` | HierarchyTokenBucketClass | `bufferBytes` (BufferBytes), `ceilBufferBytes` (CeilBufferBytes), `ceilRate` (CeilRate), `classId` (ClassId), `mtuBytes` (MTUBytes), `overheadBytes` (OverheadBytes), `parent` (Parent), `priority` (Priority), `quantumBytes` (QuantumBytes), `rate` (Rate) |
| `spec.ipoib` | IPoIB | `ignoreUserspaceMulticastGroups` (IgnoreUserspaceMulticastGroups), `mode` (Mode) |
| `spec.ipv6AcceptRA` | IPv6AcceptRA | `blackList` (BlackList), `denyList` (DenyList), `dhcpv6Client` (DHCPv6Client), `netLabel` (NetLabel), `nftSet` (NFTSet), `prefixAllowList` (PrefixAllowList), `prefixDenyList` (PrefixDenyList), `quickAck` (QuickAck), `routeAllowList` (RouteAllowList), `routeDenyList` (RouteDenyList), `routeMetric` (RouteMetric), `routeTable` (RouteTable), `routerAllowList` (RouterAllowList), `routerDenyList` (RouterDenyList), `token` (Token), `useAutonomousPrefix` (UseAutonomousPrefix), `useCaptivePortal` (UseCaptivePortal), `useDNR` (UseDNR), `useDNS` (UseDNS), `useDomains` (UseDomains), `useGateway` (UseGateway), `useHopLimit` (UseHopLimit), `useICMP6RateLimit` (UseICMP6RateLimit), `useMTU` (UseMTU), `useOnLinkPrefix` (UseOnLinkPrefix), `usePREF64` (UsePREF64), `useReachableTime` (UseReachableTime), `useRedirect` (UseRedirect), `useRetransmissionTime` (UseRetransmissionTime), `useRoutePrefix` (UseRoutePrefix) |
| `spec.ipv6AddressLabel` | IPv6AddressLabel | `label` (Label), `prefix` (Prefix) |
| `spec.ipv6PREF64Prefix` | IPv6PREF64Prefix | `lifetimeSec` (LifetimeSec), `prefix` (Prefix) |
| `spec.ipv6Prefix` | IPv6Prefix | `addressAutoconfiguration` (AddressAutoconfiguration), `assign` (Assign), `onLink` (OnLink), `preferredLifetimeSec` (PreferredLifetimeSec), `prefix` (Prefix), `routeMetric` (RouteMetric), `token` (Token), `validLifetimeSec` (ValidLifetimeSec) |
| `spec.ipv6PrefixDelegation` | IPv6PrefixDelegation | `dns` (DNS), `dnsLifetimeSec` (DNSLifetimeSec), `domains` (Domains), `emitDNS` (EmitDNS), `emitDomains` (EmitDomains), `managed` (Managed), `otherInformation` (OtherInformation), `routerLifetimeSec` (RouterLifetimeSec), `routerPreference` (RouterPreference) |
| `spec.ipv6RoutePrefix` | IPv6RoutePrefix | `lifetimeSec` (LifetimeSec), `preference` (Preference), `route` (Route) |
| `spec.ipv6SendRA` | IPv6SendRA | `dns` (DNS), `dnsLifetimeSec` (DNSLifetimeSec), `domains` (Domains), `emitDNS` (EmitDNS), `emitDomains` (EmitDomains), `homeAgent` (HomeAgent), `homeAgentLifetimeSec` (HomeAgentLifetimeSec), `homeAgentPreference` (HomeAgentPreference), `hopLimit` (HopLimit), `managed` (Managed), `otherInformation` (OtherInformation), `reachableTimeSec` (ReachableTimeSec), `retransmitSec` (RetransmitSec), `routerLifetimeSec` (RouterLifetimeSec), `routerPreference` (RouterPreference), `uplinkInterface` (UplinkInterface) |
| `spec.link` | Link | `activationPolicy` (ActivationPolicy), `allMulticast` (AllMulticast), `arp` (ARP), `group` (Group), `macAddress` (MACAddress), `mtuBytes` (MTUBytes), `multicast` (Multicast), `promiscuous` (Promiscuous), `requiredFamilyForOnline` (RequiredFamilyForOnline), `requiredForOnline` (RequiredForOnline), `unmanaged` (Unmanaged) |
| `spec.lldp` | LLDP | `mudurl` (MUDURL) |
| `spec.match` | Match | `architecture` (Architecture), `bssid` (BSSID), `credential` (Credential), `driver` (Driver), `firmware` (Firmware), `host` (Host), `kernelCommandLine` (KernelCommandLine), `kernelVersion` (KernelVersion), `kind` (Kind), `macAddress` (MACAddress), `machineTag` (MachineTag), `name` (Name), `path` (Path), `permanentMACAddress` (PermanentMACAddress), `property` (Property), `ssid` (SSID), `type` (Type), `version` (Version), `virtualization` (Virtualization), `wlanInterfaceType` (WLANInterfaceType) |
| `spec.mobileNetwork` | MobileNetwork | `allowRoaming` (AllowRoaming), `allowedAuthenticationMechanisms` (AllowedAuthenticationMechanisms), `apn` (APN), `ipFamily` (IPFamily), `operatorId` (OperatorId), `password` (Password), `pin` (PIN), `routeMetric` (RouteMetric), `useGateway` (UseGateway), `user` (User) |
| `spec.neighbor` | Neighbor | `address` (Address), `linkLayerAddress` (LinkLayerAddress), `macAddress` (MACAddress) |
| `spec.network` | Network | `activeSlave` (ActiveSlave), `address` (Address), `batmanAdvanced` (BatmanAdvanced), `bindCarrier` (BindCarrier), `bond` (Bond), `bridge` (Bridge), `configureWithoutCarrier` (ConfigureWithoutCarrier), `defaultRouteOnDevice` (DefaultRouteOnDevice), `description` (Description), `dhcp` (DHCP), `dhcpPrefixDelegation` (DHCPPrefixDelegation), `dhcpRelay` (DHCPRelay), `dhcpServer` (DHCPServer), `dhcpv6PrefixDelegation` (DHCPv6PrefixDelegation), `dns` (DNS), `dnsDefaultRoute` (DNSDefaultRoute), `dnsOverTLS` (DNSOverTLS), `dnssec` (DNSSEC), `dnssecNegativeTrustAnchors` (DNSSECNegativeTrustAnchors), `domains` (Domains), `emitLLDP` (EmitLLDP), `gateway` (Gateway), `ignoreCarrierLoss` (IgnoreCarrierLoss), `ipForward` (IPForward), `ipMasquerade` (IPMasquerade), `ipoib` (IPoIB), `ipv4AcceptLocal` (IPv4AcceptLocal), `ipv4DuplicateAddressDetectionTimeoutSec` (IPv4DuplicateAddressDetectionTimeoutSec), `ipv4Forwarding` (IPv4Forwarding), `ipv4LL` (IPv4LL), `ipv4LLRoute` (IPv4LLRoute), `ipv4LLStartAddress` (IPv4LLStartAddress), `ipv4ProxyARP` (IPv4ProxyARP), `ipv4ProxyARPPrivateVLAN` (IPv4ProxyARPPrivateVLAN), `ipv4ReversePathFilter` (IPv4ReversePathFilter), `ipv4RouteLocalnet` (IPv4RouteLocalnet), `ipv4SrcValidMark` (IPv4SrcValidMark), `ipv6AcceptRA` (IPv6AcceptRA), `ipv6AcceptRouterAdvertisements` (IPv6AcceptRouterAdvertisements), `ipv6DuplicateAddressDetection` (IPv6DuplicateAddressDetection), `ipv6Forwarding` (IPv6Forwarding), `ipv6HopLimit` (IPv6HopLimit), `ipv6LinkLocalAddressGenerationMode` (IPv6LinkLocalAddressGenerationMode), `ipv6MTUBytes` (IPv6MTUBytes), `ipv6PrefixDelegation` (IPv6PrefixDelegation), `ipv6PrivacyExtensions` (IPv6PrivacyExtensions), `ipv6ProxyNDP` (IPv6ProxyNDP), `ipv6ProxyNDPAddress` (IPv6ProxyNDPAddress), `ipv6RetransmissionTimeSec` (IPv6RetransmissionTimeSec), `ipv6SendRA` (IPv6SendRA), `ipv6StableSecretAddress` (IPv6StableSecretAddress), `ipv6Token` (IPv6Token), `ipvlan` (IPVLAN), `ipvtap` (IPVTAP), `keepConfiguration` (KeepConfiguration), `keepMaster` (KeepMaster), `l2tp` (L2TP), `linkLocalAddressing` (LinkLocalAddressing), `lldp` (LLDP), `llmnr` (LLMNR), `macsec` (MACsec), `macvlan` (MACVLAN), `macvtap` (MACVTAP), `mplsRouting` (MPLSRouting), `multicastDNS` (MulticastDNS), `multicastIGMPVersion` (MulticastIGMPVersion), `ntp` (NTP), `primarySlave` (PrimarySlave), `proxyARP` (ProxyARP), `proxyNeighbor` (ProxyNeighbor), `tunnel` (Tunnel), `useDomains` (UseDomains), `vlan` (VLAN), `vrf` (VRF), `vxlan` (VXLAN), `xfrm` (Xfrm) |
| `spec.networkEmulator` | NetworkEmulator | `delayJitterSec` (DelayJitterSec), `delaySec` (DelaySec), `duplicateRate` (DuplicateRate), `handle` (Handle), `lossRate` (LossRate), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.nextHop` | NextHop | `blackhole` (Blackhole), `family` (Family), `gateway` (Gateway), `group` (Group), `id` (Id), `onLink` (OnLink) |
| `spec.pfifo` | PFIFO | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.pfifoFast` | PFIFOFast | `handle` (Handle), `parent` (Parent) |
| `spec.pfifoHeadDrop` | PFIFOHeadDrop | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.pie` | PIE | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.qDisc` | QDisc | `handle` (Handle), `parent` (Parent) |
| `spec.quickFairQueueing` | QuickFairQueueing | `handle` (Handle), `parent` (Parent) |
| `spec.quickFairQueueingClass` | QuickFairQueueingClass | `classId` (ClassId), `maxPacketBytes` (MaxPacketBytes), `parent` (Parent), `weight` (Weight) |
| `spec.route` | Route | `destination` (Destination), `fastOpenNoCookie` (FastOpenNoCookie), `gateway` (Gateway), `gatewayOnLink` (GatewayOnLink), `gatewayOnlink` (GatewayOnlink), `hopLimit` (HopLimit), `initialAdvertisedReceiveWindow` (InitialAdvertisedReceiveWindow), `initialCongestionWindow` (InitialCongestionWindow), `ipv6Preference` (IPv6Preference), `metric` (Metric), `mtuBytes` (MTUBytes), `multiPathRoute` (MultiPathRoute), `nextHop` (NextHop), `preferredSource` (PreferredSource), `protocol` (Protocol), `quickAck` (QuickAck), `scope` (Scope), `source` (Source), `table` (Table), `tcpAdvertisedMaximumSegmentSize` (TCPAdvertisedMaximumSegmentSize), `tcpCongestionControlAlgorithm` (TCPCongestionControlAlgorithm), `tcpRetransmissionTimeoutSec` (TCPRetransmissionTimeoutSec), `ttlPropagate` (TTLPropagate), `type` (Type) |
| `spec.routingPolicyRule` | RoutingPolicyRule | `destinationPort` (DestinationPort), `family` (Family), `firewallMark` (FirewallMark), `from` (From), `goTo` (GoTo), `incomingInterface` (IncomingInterface), `invertRule` (InvertRule), `ipProtocol` (IPProtocol), `l3MasterDevice` (L3MasterDevice), `outgoingInterface` (OutgoingInterface), `priority` (Priority), `sourcePort` (SourcePort), `suppressInterfaceGroup` (SuppressInterfaceGroup), `suppressPrefixLength` (SuppressPrefixLength), `table` (Table), `to` (To), `type` (Type), `typeOfService` (TypeOfService), `user` (User) |
| `spec.sriov` | SR-IOV | `linkState` (LinkState), `macAddress` (MACAddress), `macSpoofCheck` (MACSpoofCheck), `qualityOfService` (QualityOfService), `queryReceiveSideScaling` (QueryReceiveSideScaling), `trust` (Trust), `virtualFunction` (VirtualFunction), `vlanId` (VLANId), `vlanProtocol` (VLANProtocol) |
| `spec.stochasticFairBlue` | StochasticFairBlue | `handle` (Handle), `packetLimit` (PacketLimit), `parent` (Parent) |
| `spec.stochasticFairnessQueueing` | StochasticFairnessQueueing | `handle` (Handle), `parent` (Parent), `perturbPeriodSec` (PerturbPeriodSec) |
| `spec.tokenBucketFilter` | TokenBucketFilter | `burst` (Burst), `burstBytes` (BurstBytes), `handle` (Handle), `latencySec` (LatencySec), `limitBytes` (LimitBytes), `limitSize` (LimitSize), `mpuBytes` (MPUBytes), `mtuBytes` (MTUBytes), `parent` (Parent), `peakRate` (PeakRate), `rate` (Rate) |
| `spec.trafficControlQueueingDiscipline` | TrafficControlQueueingDiscipline | `networkEmulatorDelayJitterSec` (NetworkEmulatorDelayJitterSec), `networkEmulatorDelaySec` (NetworkEmulatorDelaySec), `networkEmulatorDuplicateRate` (NetworkEmulatorDuplicateRate), `networkEmulatorLossRate` (NetworkEmulatorLossRate), `networkEmulatorPacketLimit` (NetworkEmulatorPacketLimit), `parent` (Parent) |
| `spec.trivialLinkEqualizer` | TrivialLinkEqualizer | `handle` (Handle), `id` (Id), `parent` (Parent) |

## oci.chalkos.dev { #oci-chalkos-dev }

The kinds of `oci.chalkos.dev` set how the node reaches OCI registries: the credentials of each host and the mirrors of a registry.

### Mirror { #mirror }

The mirror endpoints that chalkd tries, in order, before a registry itself.

`apiVersion: oci.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.endpoints` | list of string | required | URLs of the mirror's endpoints, which chalkd, chalkctl and the chalkos controller try in order before the registry itself. A path with a v2 segment is the registry API's root as written, as containerd's override_path takes it: https://host:5000/v2/ghcr.io serves ghcr.io/org/x at /v2/ghcr.io/org/x. Any other path is a prefix, with the API at &lt;path>/v2. Each endpoint uses the Registry of its own host, and an http:// endpoint needs that Registry to set insecure. |
| `spec.registry` | string | required | Host of the registry as image references name it, with its port unless it is 443; an IPv6 address in brackets. Unique among the Mirror documents, compared as registry hosts. |

### Registry { #registry }

The credentials and transport of an OCI registry host, with which chalkd pulls OS images. A flavor that runs containers may hand them to its container runtime too.

`apiVersion: oci.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own. It has 2 [change rules](builtins.md#rules-registry).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.ca` | string or null | `null` | How the reader verifies the host's certificate: null trusts the image's system roots; `cluster` trusts the reader's cluster CAs alone, as a node's chalkd, chalkctl with the cluster's secrets or client file, and the chalkos controller hold them; else PEM certificates, which alone verify the host. |
| `spec.clientCertificate` | `cluster` or null | `null` | Certificate the reader presents when the host asks for one: `cluster` presents the reader's certificate of its own cluster CA, a node's certificate from chalkd, an admin certificate from chalkctl and the chalkos controller; null presents none. |
| `spec.host` | string | required | Host of a registry or of a mirror's endpoint, as image references and endpoints name it, with its port unless it is 443; an IPv6 address in brackets. chalkd pulls OS images from this host with the Registry's credentials, over plain HTTP when insecure is set. Unique among the Registry documents, compared as registry hosts. |
| `spec.insecure` | boolean | `false` | Whether chalkd, chalkctl and the chalkos controller reach this host over plain HTTP, with credentials and images unencrypted, and a Mirror may name an http:// endpoint on it. Without it, they read over HTTPS alone, also from private and loopback addresses. |
| `spec.password` | secret reference or null | `null` | Password or token of the user, from a Secret; null pulls anonymously. |
| `spec.username` | string or null | `null` | User chalkd authenticates to the host as, with the password; null pulls anonymously. |

## storage.chalkos.dev { #storage-chalkos-dev }

The kinds of `storage.chalkos.dev` lay out the node's disks: the system disk and the volumes.

### SystemDisk { #systemdisk }

The disk that holds the node's system region and VAR, and the encryption of the node's storage.

`apiVersion: storage.chalkos.dev/v1alpha1`

A node's config holds at most one. It has a [change rule](builtins.md#rules-systemdisk).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.disk` | object | required | Disk holding the system region and VAR. |
| `spec.disk.model` | string or null | `null` | Glob the disk's model matches, such as `Samsung SSD 870*`. |
| `spec.disk.path` | string or null | `null` | Path of the disk below /dev, such as /dev/disk/by-id/…; excludes the selector keys. |
| `spec.disk.serial` | string or null | `null` | The disk's serial number. |
| `spec.disk.size` | string or null | `null` | Comparison the disk's size meets, such as `>= 1T`; the size has at most 18 digits without a suffix, and 15, 12, 9, 6 or 3 with K, M, G, T or P. |
| `spec.disk.type` | one of `nvme`, `ssd`, `hdd` or null | `null` | Kind of disk. |
| `spec.disk.wwn` | string or null | `null` | The disk's World Wide Name. |
| `spec.encryption.fallback` | one of `recovery-key`, `password`, `none` | `"recovery-key"` | Second keyslot asked for on the console when TPM2 unsealing fails. |
| `spec.encryption.mode` | one of `tpm2`, `none` | `"tpm2"` | Encryption of STATE, VAR and volumes: `tpm2` seals a LUKS2 key to PCR 7, `none` uses no encryption. |
| `spec.var.encryption.mode` | one of `tpm2`, `none` or null | `null` | Encryption mode of VAR, over the node's; null takes the node's. |
| `spec.var.size` | string or null | `null` | Size of VAR, such as `20G`, with at most 18 digits without a suffix, and 15, 12, 9, 6 or 3 with K, M, G, T or P; null fills the remaining space on the system disk. |

### Volume { #volume }

A partition for the node's data, on the system disk or on a disk of its own, which the node creates and mounts.

`apiVersion: storage.chalkos.dev/v1alpha1`

A node's config may hold several, each with a name of its own. It has 8 [change rules](builtins.md#rules-volume).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.disk` | object or null | `null` | Disk the volume occupies on its own; null places it on the system disk. Unique among the Volume documents by `path`, `model`, `serial`, `wwn`, `size` and `type`. |
| `spec.disk.model` | string or null | `null` | Glob the disk's model matches, such as `Samsung SSD 870*`. |
| `spec.disk.path` | string or null | `null` | Path of the disk below /dev, such as /dev/disk/by-id/…; excludes the selector keys. |
| `spec.disk.serial` | string or null | `null` | The disk's serial number. |
| `spec.disk.size` | string or null | `null` | Comparison the disk's size meets, such as `>= 1T`; the size has at most 18 digits without a suffix, and 15, 12, 9, 6 or 3 with K, M, G, T or P. |
| `spec.disk.type` | one of `nvme`, `ssd`, `hdd` or null | `null` | Kind of disk. |
| `spec.disk.wwn` | string or null | `null` | The disk's World Wide Name. |
| `spec.encryption.mode` | one of `tpm2`, `none` or null | `null` | Encryption mode of the volume, over the node's; null takes the node's. |
| `spec.exec` | boolean | `false` | Whether programs on the volume may run. Volumes are mounted `nosuid,nodev,noexec`; `true` mounts the volume `exec,nosuid,nodev`. A volume mounted at one of the image's exec paths, such as a container runtime's state directory, takes that path's options instead. Changing it mounts the volume again. |
| `spec.format` | one of `ext4`, `xfs`, `btrfs`, `swap`, `raw` | `"ext4"` | File system of the volume; `raw` leaves a raw block device, which has no mountPoint. |
| `spec.mountPoint` | string or null | `null` | Where the volume is mounted; null leaves it unmounted. Unique among the Volume documents. |
| `spec.repart` | map of string | `{}` | Extra repart.d keys of the volume's partition: Priority, Weight, PaddingWeight, PaddingMinBytes, PaddingMaxBytes, GrowFileSystem, NoAuto, ReadOnly, Flags, UUID, and FactoryReset set to `no`. Type, Label, Encrypt, TPM2PCRs, Format, SizeMinBytes, SizeMaxBytes and MountPoint come from the typed options. Any other key is refused, such as CopyFiles and CopyBlocks, which copy from the host. |
| `spec.size` | string or null | `null` | Size of the volume, such as `100G`, with at most 18 digits without a suffix, and 15, 12, 9, 6 or 3 with K, M, G, T or P; null fills the remaining space on its disk. |

## time.chalkos.dev { #time-chalkos-dev }

The kinds of `time.chalkos.dev` set how the node synchronises its clock.

### TimeSync { #timesync }

The time servers the node synchronises its clock with.

`apiVersion: time.chalkos.dev/v1alpha1`

A node's config holds at most one.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.dhcp` | boolean | `false` | Whether the node also synchronises with the time servers the network announces through DHCP, which are not authenticated. |
| `spec.servers` | list of object | `[{"host":"ptbtime1.ptb.de"},{"host":"ptbtime2.ptb.de"},{"host":"ptbtime3.ptb.de"}]` | Time servers the node synchronises its clock with, authenticated with NTS unless `nts = false`. |
| `spec.servers[].host` | string | required | Host name or address of the time server. |
| `spec.servers[].nts` | boolean | `true` | Whether the node authenticates the server with Network Time Security (NTS). |
| `spec.servers[].port` | integer from 0 to 65535 or null | `null` | UDP port of the server's NTP; null is NTP's port, 123. |

## Cluster files and lab files { #cluster-files-and-lab-files }

chalkctl reads cluster files, and chalklab a lab file and the cluster files it names. None of them is part of a node's config; [Cluster files](cluster-files.md) describes how chalkctl reads them.

### Cluster { #cluster }

A cluster: the flavor its images carry, its images, the config its nodes get, where its secrets are and its defaults for runs. Its nodes are the machines of the MachinePools that name it. Documents may hold several Clusters; each command works on one. Paths are relative to the file that declares them, and file lists take globs.

`apiVersion: fleet.chalkos.dev/v1alpha1`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.bootstrapClients` | list of object | — | Client certificates of Bootstrap CAs, with their keys, that installs present to a machine whose image carries a Bootstrap CA: the first one that CA issued, else the cluster's admin certificate. chalkctl reads the files and adds those of --bootstrap-client; the chalkos controller reads the Secrets. |
| `spec.bootstrapClients[].file` | object | — | A PEM file of the client certificate and its key, as chalkbuild bootstrap-ca client writes it, which chalkctl reads. |
| `spec.bootstrapClients[].file.path` | string | required | Path of the file, relative to the file that declares it. |
| `spec.bootstrapClients[].secretRef` | object | — | A kubernetes.io/tls Secret of the client certificate and its key, which only the chalkos controller reads. |
| `spec.bootstrapClients[].secretRef.name` | string | required | Name of the Secret. |
| `spec.configs` | list of object | — | MachineConfigs of the cluster files that every node of the cluster gets first, before the cluster's files and its pool's and its own config. Clusters share config by naming the same MachineConfigs or files. |
| `spec.configs[].name` | string | required | Name of a MachineConfig of the cluster files. |
| `spec.files` | list of string | — | Config files every node of the cluster gets after the cluster's configs, before its pool's and its own config. Clusters share config by naming the same files. |
| `spec.flavor` | string | — | The flavor every image of the cluster carries, such as chalktest; left out for images without a flavor. |
| `spec.images` | map of object | — | The images the cluster's nodes run, by name, which its pools name in imageName. |
| `spec.images.<name>.source` | object | required | Where the image comes from: exactly one of directory and oci. |
| `spec.images.<name>.source.directory` | string | — | Directory of an image build as nix build makes it, holding its metadata.json; a relative directory is relative to the file that declares it. |
| `spec.images.<name>.source.oci` | string | — | Reference of the image in an OCI registry, naming the registry and a tag or a digest, such as ghcr.io/example/node-metal:v1 or the repository@sha256:… chalkbuild push prints. chalkctl resolves a tag to its digest once per command and reads the image's header and contract layer with the credentials of docker's config; an upgrade, and an install on a node that runs the installer, have the node pull the image by that digest. |
| `spec.rollout` | object | — | Defaults of the cluster's runs, which a pool narrows. |
| `spec.rollout.allowDisruption` | boolean | — | Whether a run may disrupt the cluster's workloads. |
| `spec.rollout.maxUnavailable` | integer of at least 1 | — | How many nodes an upgrade takes down at once, the default of upgrade --max-unavailable. |
| `spec.rollout.stopOnFailure` | boolean | — | Whether a run stops at its first failure. chalkctl always does, and refuses false. |
| `spec.rollout.trial` | string | — | The trial of config apply, a duration such as 10m, the default of --try. |
| `spec.rotationPolicy` | object | — | Whether the chalkos controller rotates the cluster's CAs and materials in their renewal window; without it, it does. |
| `spec.rotationPolicy.auto` | boolean | required | Rotate material in its renewal window without an operator. |
| `spec.secrets` | object | — | Where the cluster's secrets are: at most one of file, secretRef and openbao. chalkctl reads file alone; --secrets overrides it. |
| `spec.secrets.file` | object | — | A secrets file, age-encrypted, SOPS-encrypted or plaintext. |
| `spec.secrets.file.path` | string | required | Path of the secrets file, relative to the file that declares it. |
| `spec.secrets.openbao` | object, any fields | — | An OpenBao store of the secrets, which chalkctl does not read. |
| `spec.secrets.secretRef` | object | — | A Kubernetes Secret that holds the secrets, which only the chalkos controller reads. |
| `spec.secrets.secretRef.name` | string | required | Name of the Secret. |

### MachinePool { #machinepool }

Settings a part of a cluster shares: the image its machines run, the config they get, defaults for runs and documents rendered per machine. Machines are listed in machines or declared in Machine documents that name the pool. Paths are relative to the file that declares them, and file lists take globs.

`apiVersion: fleet.chalkos.dev/v1alpha1`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.clusterRef` | object | required | The cluster the pool's nodes belong to. |
| `spec.clusterRef.name` | string | required | Name of the cluster. |
| `spec.configs` | list of object | — | MachineConfigs of the cluster files that every node of the pool gets after its cluster's config, before the pool's files and its own config. |
| `spec.configs[].name` | string | required | Name of a MachineConfig of the cluster files. |
| `spec.files` | list of string | — | Config files every node of the pool gets after the pool's configs, before its own config. |
| `spec.imageName` | string | required | The image the pool's nodes run, of its Cluster's images. |
| `spec.machines` | map of object | — | Machines of the pool by name, listed inline. A machine's name is fixed at install, which writes it into the node's certificate; its hostname defaults to it, and the storage seeds and the recovery key derive from it, so renaming a machine takes a reinstall. A machine belongs to one pool. |
| `spec.machines.<name>.address` | string | — | Where chalkctl reaches the node's chalkd: a host or host:port. |
| `spec.machines.<name>.configs` | list of object | — | The machine's own MachineConfigs, which it gets after its cluster's and its pool's config. |
| `spec.machines.<name>.configs[].name` | string | required | Name of a MachineConfig of the cluster files. |
| `spec.machines.<name>.facts` | object, any fields | — | Values about the machine that the pool's nodeTemplate reads as machine.spec.facts, such as its root disk or rack. |
| `spec.machines.<name>.files` | list of string | — | The machine's own config files, which it gets after its own configs. |
| `spec.machines.<name>.locked` | boolean | — | Leave the node out of runs over all of its cluster's nodes; a command that names the node still includes it. |
| `spec.nodeTemplate` | list of object, any fields | — | Config documents rendered for each machine of the pool and given to it after its own files. A string that is exactly ${expr} becomes the value of the CEL expression expr, of whatever type; ${expr} inside text becomes the expression's value, a string, integer or boolean. Expressions read machine: metadata.name, spec.poolRef.name, spec.address, spec.facts and spec.locked. Keys are never rendered, and other values are copied as written. |
| `spec.rollout` | object | — | Defaults of runs over the pool's nodes, which narrow the cluster's: the smaller maxUnavailable and the shorter trial win, and disruption is allowed only where both allow it. |
| `spec.rollout.allowDisruption` | boolean | — | Whether a run may disrupt the workloads of the pool's nodes. |
| `spec.rollout.maxUnavailable` | integer of at least 1 | — | How many nodes an upgrade takes down at once. |
| `spec.rollout.stopOnFailure` | boolean | — | Whether a run stops at its first failure. chalkctl always does, and refuses false. |
| `spec.rollout.trial` | string | — | The trial of config apply, a duration such as 10m. |

### Machine { #machine }

A machine of a MachinePool, declared in a document of its own instead of the pool's machines: where chalkctl reaches it, its own config and the facts its pool's nodeTemplate reads. Paths are relative to the file that declares it.

`apiVersion: fleet.chalkos.dev/v1alpha1`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.address` | string | — | Where chalkctl reaches the node's chalkd: a host or host:port. |
| `spec.clusterRef` | object | required | The cluster the machine belongs to, which its pool's clusterRef names too. |
| `spec.clusterRef.name` | string | required | Name of the Cluster. |
| `spec.configs` | list of object | — | The machine's own MachineConfigs, which it gets after its cluster's and its pool's config. |
| `spec.configs[].name` | string | required | Name of a MachineConfig of the cluster files. |
| `spec.facts` | object, any fields | — | Values about the machine that the pool's nodeTemplate reads as machine.spec.facts. |
| `spec.files` | list of string | — | The machine's own config files, which it gets after its own configs. |
| `spec.locked` | boolean | — | Leave the node out of runs over all of its cluster's nodes; a command that names the node still includes it. |
| `spec.poolRef` | object | required | The pool the machine belongs to, which gives it its image and shared files. |
| `spec.poolRef.name` | string | required | Name of the MachinePool. |

### MachineConfig { #machineconfig }

Config documents that a Cluster, MachinePool or machine names in its configs, held in the cluster files. Relative paths of the sources of its Secret documents are relative to the file that declares it.

`apiVersion: fleet.chalkos.dev/v1alpha1`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.documents` | list of object, any fields | required | Config documents, as a config file holds them: no document of fleet.chalkos.dev. Secret documents take inline values or name sources. |
| `spec.documents[].apiVersion` | string | required | The document's API version. |
| `spec.documents[].kind` | string | required | The document's kind. |
| `spec.documents[].metadata` | object, any fields | required | The document's metadata, as the kind takes it. |

### Lab { #lab }

The nodes of cluster files that chalklab runs as virtual machines, and their machines.

`apiVersion: chalklab.chalkos.dev/v1alpha1`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `spec.file` | string | required | The cluster file of the lab's nodes, or a folder of cluster files, relative to the lab file. |
| `spec.nodes` | map of object | required | The VMs of the lab by the names of their nodes in the cluster files. |
| `spec.nodes.<name>.cpus` | integer of at least 1 | `2` | Number of the VM's virtual CPUs. |
| `spec.nodes.<name>.disks` | list of object | `[{"size":"16G"}]` | The VM's disks: the first holds the node's image, the others start empty. |
| `spec.nodes.<name>.disks[].serial` | string | — | Serial number the disk reports to the node, up to 20 letters, digits, _ and -, for a SystemDisk or Volume to select it by. |
| `spec.nodes.<name>.disks[].size` | string | required | Size of the disk in bytes, or with a K, M, G or T suffix, such as 16G. |
| `spec.nodes.<name>.forwards` | list of integer from 1 to 65535 | — | TCP ports of the node that the host reaches at a free port on 127.0.0.1 each, which chalklab status lists. The node's chalkd has its own anyway. |
| `spec.nodes.<name>.mac` | string | required | MAC address of the VM's NIC on the lab network, which the node's Network document must match. |
| `spec.nodes.<name>.memory` | integer of at least 512 | `2048` | Memory of the VM in MiB. |

Sources: the JSON Schemas in the `schemas` directory of an image
[build](image-layout.md#outputs-of-an-image-build) without a flavor, from
`modules/node/kinds/builtin/` and the tables of the image's systemd-networkd, and the schemas
of cluster files in `pkg/fleet/schemas/` and `pkg/chalklab/chalklab.chalkos.dev_v1alpha1_Lab.json`.
