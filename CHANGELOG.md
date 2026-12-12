# Changelog

## [0.35.1](https://github.com/chalkos-dev/chalkos/compare/v0.35.0...v0.35.1) (2026-12-12)


### Bug Fixes

* **engine:** let a container node's disrupt hand over ([#503](https://github.com/chalkos-dev/chalkos/issues/503)) ([aa8c65d](https://github.com/chalkos-dev/chalkos/commit/aa8c65df33480640db7389a97dcda8e5e4288486))
* **engine:** refuse a container node's reboot before its hooks run ([#501](https://github.com/chalkos-dev/chalkos/issues/501)) ([bb5f24f](https://github.com/chalkos-dev/chalkos/commit/bb5f24fafe6b3fad58c1db2934c881ee4b70344d))
* **nix:** turn off wait-online, the machine ID commit and /var/empty's +i on the container platform ([#499](https://github.com/chalkos-dev/chalkos/issues/499)) ([ec3db7a](https://github.com/chalkos-dev/chalkos/commit/ec3db7a4654a9d86251682fbf475b1a383c82809))

## [0.35.0](https://github.com/chalkos-dev/chalkos/compare/v0.34.0...v0.35.0) (2026-12-12)


### Features

* run chalkos nodes as containers for testing ([#496](https://github.com/chalkos-dev/chalkos/issues/496)) ([9707945](https://github.com/chalkos-dev/chalkos/commit/97079459c7456f00ce32c84579451c9c0ce2118e))

## [0.34.0](https://github.com/chalkos-dev/chalkos/compare/v0.33.1...v0.34.0) (2026-12-11)


### Features

* **bringup:** report each joined node ([#489](https://github.com/chalkos-dev/chalkos/issues/489)) ([9fb8b8a](https://github.com/chalkos-dev/chalkos/commit/9fb8b8a7e0bec23d7b51705ff723cb28e08341cd))
* **engine:** disruption runs that hand a held node over ([#491](https://github.com/chalkos-dev/chalkos/issues/491)) ([d463b4b](https://github.com/chalkos-dev/chalkos/commit/d463b4b8bec14c658bfcb9ab92a37205d25bd9e1))
* **fleet:** the disrupt Operation ([#488](https://github.com/chalkos-dev/chalkos/issues/488)) ([ee5fdd5](https://github.com/chalkos-dev/chalkos/commit/ee5fdd5a688898c6e88b60eaa7df30216dd83f43))


### Bug Fixes

* **bringup:** report each node once and bound awaited joins ([#492](https://github.com/chalkos-dev/chalkos/issues/492)) ([f677996](https://github.com/chalkos-dev/chalkos/commit/f67799612a6a62c512d3f49e916eccb8440737e1))

## [0.33.1](https://github.com/chalkos-dev/chalkos/compare/v0.33.0...v0.33.1) (2026-12-11)


### Bug Fixes

* **client:** refuse an address without a host ([#481](https://github.com/chalkos-dev/chalkos/issues/481)) ([8603ead](https://github.com/chalkos-dev/chalkos/commit/8603ead5ebdc6119b9adffc7b72e603ab7a03d22))
* **engine:** deliver a run's renewed certificate only to the node checked ([#480](https://github.com/chalkos-dev/chalkos/issues/480)) ([60b5fd3](https://github.com/chalkos-dev/chalkos/commit/60b5fd317df1bcab4c0844b9709900d1c8b476ba))
* **install:** install from the installer's ISO ([#483](https://github.com/chalkos-dev/chalkos/issues/483)) ([f708d39](https://github.com/chalkos-dev/chalkos/commit/f708d39cf7cc6ab27c624ac64ec21ddc966912b8))
* **materials:** count a unit pending while its grant is unfinished ([#482](https://github.com/chalkos-dev/chalkos/issues/482)) ([36d2c05](https://github.com/chalkos-dev/chalkos/commit/36d2c05046f61b43ccf8108e72b3b6d23ed7fcce))
* **operation:** print a step's text output when the run is cancelled after it ([#479](https://github.com/chalkos-dev/chalkos/issues/479)) ([6573900](https://github.com/chalkos-dev/chalkos/commit/657390096750f3567fa41e3ad86c93c94770c64f))
* **rotation:** skip revoked nodes that refuse a resumed run ([#484](https://github.com/chalkos-dev/chalkos/issues/484)) ([812fbea](https://github.com/chalkos-dev/chalkos/commit/812fbea3be436e639f2e234c9fd8d68a4503f068))

## [0.33.0](https://github.com/chalkos-dev/chalkos/compare/v0.32.1...v0.33.0) (2026-12-11)


### Features

* **chalkbuild:** copy container images by digest ([#471](https://github.com/chalkos-dev/chalkos/issues/471)) ([896323d](https://github.com/chalkos-dev/chalkos/commit/896323d2d6ef65709a567de947f6807b933cdef3))

## [0.32.1](https://github.com/chalkos-dev/chalkos/compare/v0.32.0...v0.32.1) (2026-12-11)


### Bug Fixes

* **chalkctl:** dry-run every node of the cluster without node names ([#460](https://github.com/chalkos-dev/chalkos/issues/460)) ([eb6ecd3](https://github.com/chalkos-dev/chalkos/commit/eb6ecd3915c016e00a712b7e6ff33573b5e217d7))
* **chalkctl:** record config confirm and rollback in the run record ([#459](https://github.com/chalkos-dev/chalkos/issues/459)) ([869f34f](https://github.com/chalkos-dev/chalkos/commit/869f34f738926a92a835cfb75cd47290959677c3))
* **chalkctl:** take the nodes' newest fence in the exported run record ([#461](https://github.com/chalkos-dev/chalkos/issues/461)) ([c70e2f6](https://github.com/chalkos-dev/chalkos/commit/c70e2f6f1ebf47779e88a2b8f395be893b57aa62))


### Dependencies

* update Go to 1.27.5 ([#466](https://github.com/chalkos-dev/chalkos/issues/466)) ([a5c39e6](https://github.com/chalkos-dev/chalkos/commit/a5c39e69e69002dc5efea48bb0d5ad6b0a832550))
* update module golang.org/x/net to v0.64.0 [security] ([#462](https://github.com/chalkos-dev/chalkos/issues/462)) ([305e3c2](https://github.com/chalkos-dev/chalkos/commit/305e3c20052b28b0256b170003fc1d4ac89fb7e8))

## [0.32.0](https://github.com/chalkos-dev/chalkos/compare/v0.31.1...v0.32.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* **chalkctl:** ~/.config/chalkos/age.key is no longer read. Move the key to ~/.config/sops/age/keys.txt or point SOPS_AGE_KEY_FILE at it.

### Features

* **chalkctl:** find age identities as SOPS does ([#453](https://github.com/chalkos-dev/chalkos/issues/453)) ([fedf0ef](https://github.com/chalkos-dev/chalkos/commit/fedf0effd54f8defc6e1fe40c36138ec3a36514f))


### Bug Fixes

* **chalkctl:** say why status leaves a node's config uncompared ([#449](https://github.com/chalkos-dev/chalkos/issues/449)) ([5c85cb0](https://github.com/chalkos-dev/chalkos/commit/5c85cb0e046e2e444fab71f9fa0efea7f9844b37))
* **engine:** return a typed refusal for disruptive gates ([#447](https://github.com/chalkos-dev/chalkos/issues/447)) ([407471a](https://github.com/chalkos-dev/chalkos/commit/407471ac3f6e34a3959d5201988f8edd083d5b74))
* **engine:** settle a resumed run only around waves it changes ([#450](https://github.com/chalkos-dev/chalkos/issues/450)) ([eefba61](https://github.com/chalkos-dev/chalkos/commit/eefba615a187a239701c7edebb9c18270e7d3f9a))
* **fleet:** default a Cluster's paused to false; name an exported record ([#451](https://github.com/chalkos-dev/chalkos/issues/451)) ([bf06801](https://github.com/chalkos-dev/chalkos/commit/bf068013766174ebcc7c3c3c6ea77ba7d12bb6bc))

## [0.31.1](https://github.com/chalkos-dev/chalkos/compare/v0.31.0...v0.31.1) (2026-12-10)


### Bug Fixes

* **chalkctl:** check upgrade materials with a client file ([#445](https://github.com/chalkos-dev/chalkos/issues/445)) ([e59fc9a](https://github.com/chalkos-dev/chalkos/commit/e59fc9a32516479b6402f34620bc7e7832487108))

## [0.31.0](https://github.com/chalkos-dev/chalkos/compare/v0.30.0...v0.31.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* **chalklab:** client new without --out writes into a context, and --overwrite applies only to --out and --certs-dir.
* **chalkctl:** client new without --out writes into a context, and --overwrite applies only to --out and --certs-dir.
* **chalkctl:** $CHALKOSFILE, $CHALKOSCLUSTER, $CHALKOSCONFIG and the default client file ~/.config/chalkos/config are gone; contexts replace them. --config is renamed --client, and NodeFlags.Config is NodeFlags.Client. client new needs --out until it writes into contexts.

### Features

* **chalkbuild:** trust the client file's cluster CA ([#440](https://github.com/chalkos-dev/chalkos/issues/440)) ([7da2177](https://github.com/chalkos-dev/chalkos/commit/7da21771d00c00cbfdc263705c66591385eb2ed9))
* **chalkctl:** issue clients into contexts ([#438](https://github.com/chalkos-dev/chalkos/issues/438)) ([5a142c1](https://github.com/chalkos-dev/chalkos/commit/5a142c1a348230935ee8cc4ee3fe4cc6bb69b5e6))
* **chalkctl:** select clusters with contexts ([#437](https://github.com/chalkos-dev/chalkos/issues/437)) ([96f880e](https://github.com/chalkos-dev/chalkos/commit/96f880eb976c569b37fa539c8759ec2f4ffb4d7f))
* **chalklab:** register a context per lab cluster ([#439](https://github.com/chalkos-dev/chalkos/issues/439)) ([029ff42](https://github.com/chalkos-dev/chalkos/commit/029ff42443f98f918265aed7a637c9f6b1a5792d))


### Bug Fixes

* **chalkctl:** apply contexts before the streams, in completion and bootstrap ([#444](https://github.com/chalkos-dev/chalkos/issues/444)) ([64086af](https://github.com/chalkos-dev/chalkos/commit/64086aff8205afbde62b29f59ad945c3ebc813f1))

## [0.30.0](https://github.com/chalkos-dev/chalkos/compare/v0.29.0...v0.30.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* **fleet:** configs, structured MachineConfigs and CEL for chalkctl-only fields ([#433](https://github.com/chalkos-dev/chalkos/issues/433))

### Features

* **fleet:** configs, structured MachineConfigs and CEL for chalkctl-only fields ([#433](https://github.com/chalkos-dev/chalkos/issues/433)) ([4fc2326](https://github.com/chalkos-dev/chalkos/commit/4fc2326f7b6a4923dc0aa8c14018f948cd5e8ad3))

## [0.29.0](https://github.com/chalkos-dev/chalkos/compare/v0.28.0...v0.29.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* **chalkbuild:** chalkctl image pull is removed; use chalkbuild pull.

### Features

* **chalkbuild:** pull images with chalkbuild pull, with --ca and --client-file ([#431](https://github.com/chalkos-dev/chalkos/issues/431)) ([59c4ca8](https://github.com/chalkos-dev/chalkos/commit/59c4ca842c0466bef8fef2aec9b493ed685c45cc))
* **chalkctl:** bring a cluster back from the controller with cluster export ([#425](https://github.com/chalkos-dev/chalkos/issues/425)) ([ae547d4](https://github.com/chalkos-dev/chalkos/commit/ae547d4ee8b0086365eb30e792b5b314297c26cf))
* **chalkctl:** hand a cluster to the chalkos controller with cluster import ([#424](https://github.com/chalkos-dev/chalkos/issues/424)) ([b9ece6b](https://github.com/chalkos-dev/chalkos/commit/b9ece6b6a26228f28e533c4dc3ee562c9a8c5e00))
* **fleet:** convert a cluster of files into controller objects ([#421](https://github.com/chalkos-dev/chalkos/issues/421)) ([6c69c7b](https://github.com/chalkos-dev/chalkos/commit/6c69c7bae144c1503ea93fb39f1fec30db6e54a3))
* **fleet:** read images through Mirror and Registry documents ([#429](https://github.com/chalkos-dev/chalkos/issues/429)) ([1f4ce3f](https://github.com/chalkos-dev/chalkos/commit/1f4ce3ff8c266f99747289a58d577e815c8b1e00))
* **nix:** export the program SBOM function ([#418](https://github.com/chalkos-dev/chalkos/issues/418)) ([23a7365](https://github.com/chalkos-dev/chalkos/commit/23a7365101e07fa12400ba22666bd1b595165f6f))
* **oci:** pull OS images from registries of the cluster's own CA ([#428](https://github.com/chalkos-dev/chalkos/issues/428)) ([20fd99d](https://github.com/chalkos-dev/chalkos/commit/20fd99d8f34a1287348355f0093b309f0410061b))


### Bug Fixes

* cluster export review findings ([#427](https://github.com/chalkos-dev/chalkos/issues/427)) ([31458d7](https://github.com/chalkos-dev/chalkos/commit/31458d7e0b96493c16ed1ec57a1f4df96eac7af2))

## [0.28.0](https://github.com/chalkos-dev/chalkos/compare/v0.27.0...v0.28.0) (2026-12-09)


### Features

* **fleet:** add Endpoint objects ([#414](https://github.com/chalkos-dev/chalkos/issues/414)) ([19e6645](https://github.com/chalkos-dev/chalkos/commit/19e664544684ceec6ff012a8ef9cdf6cf2fdb320))
* **fleet:** give a cluster the documents of its Endpoint objects ([#415](https://github.com/chalkos-dev/chalkos/issues/415)) ([d7bb05e](https://github.com/chalkos-dev/chalkos/commit/d7bb05ed14dc1e3574e50b0f827953d7a7a14c2e))

## [0.27.0](https://github.com/chalkos-dev/chalkos/compare/v0.26.1...v0.27.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* **chalklab:** chalklab create has no --secrets flag; give each Cluster spec.secrets.file instead.

### Features

* **chalklab:** run labs of several clusters from their cluster files ([#411](https://github.com/chalkos-dev/chalkos/issues/411)) ([567012b](https://github.com/chalkos-dev/chalkos/commit/567012b503451485639130c38ca0d2eb0a968030))


### Bug Fixes

* **chalklab:** wait for each node at the port the lab assigned it ([#413](https://github.com/chalkos-dev/chalkos/issues/413)) ([45969a7](https://github.com/chalkos-dev/chalkos/commit/45969a7dd7082e1f115d542b57d09003dbd15f59))

## [0.26.1](https://github.com/chalkos-dev/chalkos/compare/v0.26.0...v0.26.1) (2026-12-09)


### Bug Fixes

* **chalkctl:** resolve the cluster consistently with $CHALKOSCLUSTER ([#408](https://github.com/chalkos-dev/chalkos/issues/408)) ([092b265](https://github.com/chalkos-dev/chalkos/commit/092b2656f923431bdecc743d8742e145fc0137d8))

## [0.26.0](https://github.com/chalkos-dev/chalkos/compare/v0.25.0...v0.26.0) (2026-12-09)


### Features

* **chalkctl:** pick the cluster with -c or $CHALKOSCLUSTER ([#407](https://github.com/chalkos-dev/chalkos/issues/407)) ([cf0650a](https://github.com/chalkos-dev/chalkos/commit/cf0650a37fbec38282c0b50192386ec2c3405cca))


### Bug Fixes

* **materials:** hold an empty cut on a node without materials ([#405](https://github.com/chalkos-dev/chalkos/issues/405)) ([7664391](https://github.com/chalkos-dev/chalkos/commit/766439116733593f969ae858d4a645f16c7fdac8))

## [0.25.0](https://github.com/chalkos-dev/chalkos/compare/v0.24.0...v0.25.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* **rotation:** finish guards instead of pauses ([#401](https://github.com/chalkos-dev/chalkos/issues/401))
* **rotation:** rotate the cluster CA without pauses ([#388](https://github.com/chalkos-dev/chalkos/issues/388))

### Features

* **fleet:** add Operations and when node certificates are due ([#394](https://github.com/chalkos-dev/chalkos/issues/394)) ([8e20489](https://github.com/chalkos-dev/chalkos/commit/8e2048975f069bedb88c0fe7ed175a48cfc16b85))
* **fleet:** record what an Operation's outputs derive from ([#400](https://github.com/chalkos-dev/chalkos/issues/400)) ([cfebea0](https://github.com/chalkos-dev/chalkos/commit/cfebea008eab3b9bd5e072fd7f478eeb0736b384))
* give images a Bootstrap CA of their own and present its installer clients ([#385](https://github.com/chalkos-dev/chalkos/issues/385)) ([c5aeac1](https://github.com/chalkos-dev/chalkos/commit/c5aeac15b0c34816aadff7f771981715e935993f))
* **orchestration:** declare what an operation's outputs derive from ([#399](https://github.com/chalkos-dev/chalkos/issues/399)) ([e0607c0](https://github.com/chalkos-dev/chalkos/commit/e0607c05e9e037d4ca0a65a03f772e1307f74727))
* **rotation:** cross-sign a rotating x509-ca material that asks for it ([#403](https://github.com/chalkos-dev/chalkos/issues/403)) ([f5c5eab](https://github.com/chalkos-dev/chalkos/commit/f5c5eab29f133a299d0fad3149e82929aa3ac28a))
* **rotation:** finish guards instead of pauses ([#401](https://github.com/chalkos-dev/chalkos/issues/401)) ([04a86f6](https://github.com/chalkos-dev/chalkos/commit/04a86f6b53011c7962d3963a9077de9ad39daccc))
* **rotation:** rotate the cluster CA without pauses ([#388](https://github.com/chalkos-dev/chalkos/issues/388)) ([46c4e3b](https://github.com/chalkos-dev/chalkos/commit/46c4e3bb4d247dce9a90297973677e85e7444849))
* **rotation:** wait at the finish for stale outputs ([#402](https://github.com/chalkos-dev/chalkos/issues/402)) ([4905d93](https://github.com/chalkos-dev/chalkos/commit/4905d939b7936db535397f21cc0faf927b7881b0))
* **sdk:** renew one node's certificate from a run's setup ([#393](https://github.com/chalkos-dev/chalkos/issues/393)) ([12131b1](https://github.com/chalkos-dev/chalkos/commit/12131b1ffe2d59e77378f804cd12a092539358fe))


### Bug Fixes

* cover unrecorded lifetimes, clock skew and an interrupted accept in the cluster CA rotation ([#398](https://github.com/chalkos-dev/chalkos/issues/398)) ([3dacb50](https://github.com/chalkos-dev/chalkos/commit/3dacb5054f645c4f338410ef0847150ad977e691))
* **fleet:** keep a Machine being deleted in its cluster until it is removed ([#390](https://github.com/chalkos-dev/chalkos/issues/390)) ([e7b31a8](https://github.com/chalkos-dev/chalkos/commit/e7b31a89f34826b474b45dcdd2c25f7dd5879ac4))
* **fleet:** leave out a Machine being deleted whose pool is gone ([#395](https://github.com/chalkos-dev/chalkos/issues/395)) ([ddb3ef0](https://github.com/chalkos-dev/chalkos/commit/ddb3ef031e4c61f2fdbc672f21e53c1d0d29715b))
* **sdk:** deliver a renewed node certificate only to the node checked ([#396](https://github.com/chalkos-dev/chalkos/issues/396)) ([c2be955](https://github.com/chalkos-dev/chalkos/commit/c2be9551da94c56ce97717178c58c29cd2f923f1))

## [0.24.0](https://github.com/chalkos-dev/chalkos/compare/v0.23.0...v0.24.0) (2026-12-08)


### ⚠ BREAKING CHANGES

* **sdk:** client files are a new version; issue them again with chalkctl client new --cluster.
* **pki:** the material nodeCA and the target node-ca are renamed, and so are the pki, pkitest and secretstest functions that named the node CA.
* **node:** the node API, nodetrust's files, the hook's delivery trust and the status names renamed their OS CA and node CA fields.
* **clustersecrets:** keep one cluster's secrets per file ([#379](https://github.com/chalkos-dev/chalkos/issues/379))

### Features

* **clustersecrets:** keep one cluster's secrets per file ([#379](https://github.com/chalkos-dev/chalkos/issues/379)) ([d8dc2a2](https://github.com/chalkos-dev/chalkos/commit/d8dc2a223d5a7faa6d27029bd93a6d90e3b5009b))
* **node:** trust the cluster CA in the node API ([#381](https://github.com/chalkos-dev/chalkos/issues/381)) ([92c7b9a](https://github.com/chalkos-dev/chalkos/commit/92c7b9a898e99d105fcfef0ece4ef30242ffe06d))
* **sdk:** keep a cluster's secrets in a Kubernetes Secret ([#384](https://github.com/chalkos-dev/chalkos/issues/384)) ([9b7209e](https://github.com/chalkos-dev/chalkos/commit/9b7209ee13066dfc17d212161a66ead7b80a2ea5))


### Code Refactoring

* **pki:** call the node CA the node issuer ([#382](https://github.com/chalkos-dev/chalkos/issues/382)) ([edfccb4](https://github.com/chalkos-dev/chalkos/commit/edfccb4859274d701fba2693324240c33ed6324c))
* **sdk:** name the cluster's trust in the SDK and the client file ([#383](https://github.com/chalkos-dev/chalkos/issues/383)) ([4e8eccd](https://github.com/chalkos-dev/chalkos/commit/4e8eccde53e1cb6539680b1f6f1eee40b07910a9))

## [0.23.0](https://github.com/chalkos-dev/chalkos/compare/v0.22.0...v0.23.0) (2026-12-08)


### ⚠ BREAKING CHANGES

* **chalkctl:** -f no longer follows on chalkctl logs or chalklab console; use --follow.
* **fleet:** documents with a Fleet are refused, and a standalone Machine needs clusterRef.
* **chalkctl:** commands on documents of several Clusters need --cluster, and a node no longer picks its cluster.
* osCA is no argument of mkImages, mkImage or mkInstaller; chalkos.maintenance.osCA is chalkos.maintenance.bootstrapCA. Give bootstrapCA = chalkos.lib.osCAOf ./secrets.pub.json for the previous behaviour.

### Features

* **chalkctl:** read cluster files with -f/--file ([#378](https://github.com/chalkos-dev/chalkos/issues/378)) ([f2c3525](https://github.com/chalkos-dev/chalkos/commit/f2c35251765f670e2b08206d11cf45bd0f841700))
* **fleet:** drop the Fleet; a Cluster names its images and secrets ([#377](https://github.com/chalkos-dev/chalkos/issues/377)) ([b692a52](https://github.com/chalkos-dev/chalkos/commit/b692a52f34a6a81f7a2aa89eebc6b9fccb829239))
* **pki:** add a cluster CA ([#372](https://github.com/chalkos-dev/chalkos/issues/372)) ([f580096](https://github.com/chalkos-dev/chalkos/commit/f580096e123555fb948e4eeb0eabd8e1db5922be))
* rename the image's OS CA to a Bootstrap CA ([#374](https://github.com/chalkos-dev/chalkos/issues/374)) ([5a47a9d](https://github.com/chalkos-dev/chalkos/commit/5a47a9d71ae44eff8f79dbfe9d67a118e18f5290))


### Bug Fixes

* check the Bootstrap CA at build time and bootstrap clients with their chain ([#375](https://github.com/chalkos-dev/chalkos/issues/375)) ([ec69de8](https://github.com/chalkos-dev/chalkos/commit/ec69de85a60b6352e9fded5ce52e595810fa6172))


### Code Refactoring

* **chalkctl:** run each command on one cluster ([#376](https://github.com/chalkos-dev/chalkos/issues/376)) ([d8afece](https://github.com/chalkos-dev/chalkos/commit/d8afece11fe388bd8aebf471d22dd95a17836870))

## [0.22.0](https://github.com/chalkos-dev/chalkos/compare/v0.21.0...v0.22.0) (2026-12-08)


### Features

* **fleet:** an Unreachable phase for Machines whose node isn't reached ([#360](https://github.com/chalkos-dev/chalkos/issues/360)) ([6d58b48](https://github.com/chalkos-dev/chalkos/commit/6d58b480403475e00dd18df6247282c40c5e8150))
* **fleet:** build a fleet from documents and a source of config files ([#345](https://github.com/chalkos-dev/chalkos/issues/345)) ([9a1ff79](https://github.com/chalkos-dev/chalkos/commit/9a1ff79582c90f23360fe16a994171b1bb90202f))
* **fleet:** Kubernetes API types, the fleet from cluster objects and a Secret resolver ([#349](https://github.com/chalkos-dev/chalkos/issues/349)) ([eec0544](https://github.com/chalkos-dev/chalkos/commit/eec0544fd35a4cf67e381a3bc4d24f085f4e7e3c))
* **fleet:** Machine.spec.fingerprint for the controller ([#352](https://github.com/chalkos-dev/chalkos/issues/352)) ([f54960a](https://github.com/chalkos-dev/chalkos/commit/f54960a31b59a2b4074fadd8d4f0671a4ce976a7))
* **fleet:** record runs in Cluster and Machine status ([#365](https://github.com/chalkos-dev/chalkos/issues/365)) ([74c9026](https://github.com/chalkos-dev/chalkos/commit/74c902637cce7065a83f61e2b98f1aafb6932320))
* **schematest:** embed the fixture schemas it serves ([#362](https://github.com/chalkos-dev/chalkos/issues/362)) ([71efbff](https://github.com/chalkos-dev/chalkos/commit/71efbffff78f062b4e38e310f44ffd1f7a02d749))
* **sdk:** bring a cluster of fleet documents up with bringup.Cluster ([#363](https://github.com/chalkos-dev/chalkos/issues/363)) ([aeb3cc0](https://github.com/chalkos-dev/chalkos/commit/aeb3cc01d2131b4f2536b0ebc2f6e91ff7d35db7))
* **sdk:** give a registry image to deliver.Upgrade ([#357](https://github.com/chalkos-dev/chalkos/issues/357)) ([791fb37](https://github.com/chalkos-dev/chalkos/commit/791fb3786bcc26e4458c6221ea403b2dbe07824c))
* **sdk:** install a registry image onto the installer's disk ([#354](https://github.com/chalkos-dev/chalkos/issues/354)) ([07ee558](https://github.com/chalkos-dev/chalkos/commit/07ee55818a8e5d2b29db0b7e5d42ebe27446ff82))
* **sdk:** keep a cluster's run record and Lease in Kubernetes ([#366](https://github.com/chalkos-dev/chalkos/issues/366)) ([0515c6f](https://github.com/chalkos-dev/chalkos/commit/0515c6f06b37bf71a53657647827da30b6424dae))
* **sdk:** move config apply's delivery front end into pkg/sdk/deliver ([#350](https://github.com/chalkos-dev/chalkos/issues/350)) ([c35d30c](https://github.com/chalkos-dev/chalkos/commit/c35d30cbc52466d7db51ffd2e8a08b8e3b29e746))
* **sdk:** move run setup into pkg/sdk/runsetup ([#361](https://github.com/chalkos-dev/chalkos/issues/361)) ([d6e39e0](https://github.com/chalkos-dev/chalkos/commit/d6e39e0140fda44ca05c5716dcb4142092b9fdc1))
* **sdk:** move upgrade's front end into deliver.Upgrade ([#355](https://github.com/chalkos-dev/chalkos/issues/355)) ([8b33178](https://github.com/chalkos-dev/chalkos/commit/8b33178feed7fa16d6acf85fc8527468eff70d0b))
* **sdk:** read a cluster's material declarations in the SDK ([#358](https://github.com/chalkos-dev/chalkos/issues/358)) ([03c0473](https://github.com/chalkos-dev/chalkos/commit/03c04733ddc2118405ac52b1ad529e572d72597c))
* **sdk:** resolve Secret sources through secretsource.Resolver ([#348](https://github.com/chalkos-dev/chalkos/issues/348)) ([e446ba6](https://github.com/chalkos-dev/chalkos/commit/e446ba6f1dd0697467050055d4661ede4fe38d57))
* **sdk:** tell a run refused on a degraded cluster by ErrDegraded ([#369](https://github.com/chalkos-dev/chalkos/issues/369)) ([24ff21e](https://github.com/chalkos-dev/chalkos/commit/24ff21e1c40567b0a1ad3a121485b51ca1bdcee3))


### Bug Fixes

* **fleet:** refuse files-only sources in Build and require a Source ([#347](https://github.com/chalkos-dev/chalkos/issues/347)) ([f3de0a5](https://github.com/chalkos-dev/chalkos/commit/f3de0a5b6da2728c1254a2788749a4ba26fb4ee0))
* **sdk:** default bringup.Cluster's poll and refuse a missing Record ([#364](https://github.com/chalkos-dev/chalkos/issues/364)) ([98df483](https://github.com/chalkos-dev/chalkos/commit/98df483f1aa67e1509549f058b361bbdb1c73f61))
* **sdk:** name the pool image's platform when Find skips a node ([#359](https://github.com/chalkos-dev/chalkos/issues/359)) ([e1fff04](https://github.com/chalkos-dev/chalkos/commit/e1fff04a97d10bd3773c3a44a63ae1280503b173))
* **sdk:** tighten the cluster Lease and run record redaction ([#368](https://github.com/chalkos-dev/chalkos/issues/368)) ([cf151d6](https://github.com/chalkos-dev/chalkos/commit/cf151d662e5068d6a8808866692fb2aaf66fd49c))

## [0.21.0](https://github.com/chalkos-dev/chalkos/compare/v0.20.1...v0.21.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* **fleet:** MachinePool, Machine documents and nodeTemplate ([#343](https://github.com/chalkos-dev/chalkos/issues/343))

### Features

* **fleet:** MachinePool, Machine documents and nodeTemplate ([#343](https://github.com/chalkos-dev/chalkos/issues/343)) ([253565f](https://github.com/chalkos-dev/chalkos/commit/253565fa7f4377f02cb63b8a6b666fb8b40c40d2))


### Bug Fixes

* **hook:** let a hook read the materials it is granted ([#339](https://github.com/chalkos-dev/chalkos/issues/339)) ([e5180a6](https://github.com/chalkos-dev/chalkos/commit/e5180a60be6c90c65d1c5380e37556abe0962a57))
* **rotation:** rotate the node CA a node's declarations give it ([#338](https://github.com/chalkos-dev/chalkos/issues/338)) ([7f4d1d8](https://github.com/chalkos-dev/chalkos/commit/7f4d1d8c331b1de1bb8fbb25e7196eabb4a4c547))

## [0.20.1](https://github.com/chalkos-dev/chalkos/compare/v0.20.0...v0.20.1) (2026-12-07)


### Bug Fixes

* **operation:** print each step and message once ([#315](https://github.com/chalkos-dev/chalkos/issues/315)) ([26fb7be](https://github.com/chalkos-dev/chalkos/commit/26fb7bead56a1a81968f77eef892ed3da55fa60a))


### Dependencies

* update the flake inputs ([#317](https://github.com/chalkos-dev/chalkos/issues/317)) ([a419190](https://github.com/chalkos-dev/chalkos/commit/a4191903e1937be9483b09c80ace77ce03b753ed))

## [0.20.0](https://github.com/chalkos-dev/chalkos/compare/v0.19.1...v0.20.0) (2026-12-07)


### Features

* **operation:** encode base64 in render templates ([#308](https://github.com/chalkos-dev/chalkos/issues/308)) ([5f93614](https://github.com/chalkos-dev/chalkos/commit/5f9361444d03b3f8bc865ac2d63317608cc85741))
* **orchestration:** pass the run's flags to the plan hook ([#311](https://github.com/chalkos-dev/chalkos/issues/311)) ([048d39a](https://github.com/chalkos-dev/chalkos/commit/048d39a670ac1d80ead4f86527cd7342cbd7e812))


### Bug Fixes

* **bringup:** wait for a node that does not answer yet ([#313](https://github.com/chalkos-dev/chalkos/issues/313)) ([6261d32](https://github.com/chalkos-dev/chalkos/commit/6261d3285da6312f6f59e0960f2b9f848515f708))
* **chalkctl:** keep a hook table's column order ([e3a365b](https://github.com/chalkos-dev/chalkos/commit/e3a365bb824d2253add8b98ed590970e238647d3))
* **engine:** settle only after waves that change a node ([#312](https://github.com/chalkos-dev/chalkos/issues/312)) ([b3fdc95](https://github.com/chalkos-dev/chalkos/commit/b3fdc95085427894f7322d2aff00bdd2e0c98018))
* **hook:** keep a hook table's column order ([#309](https://github.com/chalkos-dev/chalkos/issues/309)) ([e3a365b](https://github.com/chalkos-dev/chalkos/commit/e3a365bb824d2253add8b98ed590970e238647d3))

## [0.19.1](https://github.com/chalkos-dev/chalkos/compare/v0.19.0...v0.19.1) (2026-12-07)


### Bug Fixes

* **chalkctl:** cut materials by the descriptor's roles ([#302](https://github.com/chalkos-dev/chalkos/issues/302)) ([f7279f2](https://github.com/chalkos-dev/chalkos/commit/f7279f2c3466b93d30c190790ad9905b2f21482a))

## [0.19.0](https://github.com/chalkos-dev/chalkos/compare/v0.18.0...v0.19.0) (2026-12-07)


### Features

* **chalkd:** the materials a node holds as a built-in fact ([#300](https://github.com/chalkos-dev/chalkos/issues/300)) ([8d37e09](https://github.com/chalkos-dev/chalkos/commit/8d37e095590745d4f7e0c03027c6c99b9f2355bb))


### Bug Fixes

* main's release-eval and go-unit checks ([#299](https://github.com/chalkos-dev/chalkos/issues/299)) ([d61e8a3](https://github.com/chalkos-dev/chalkos/commit/d61e8a369f03a70000ba9474f502108b0bb3d4b3))


### Dependencies

* update the go modules ([#298](https://github.com/chalkos-dev/chalkos/issues/298)) ([3f4e2bb](https://github.com/chalkos-dev/chalkos/commit/3f4e2bb259d75aa92ed16d549fe0753e9fd60870))

## [0.18.0](https://github.com/chalkos-dev/chalkos/compare/v0.17.0...v0.18.0) (2026-12-06)


### Features

* **orchestration:** pause a run at a node's ready gate ([#294](https://github.com/chalkos-dev/chalkos/issues/294)) ([1ea9b11](https://github.com/chalkos-dev/chalkos/commit/1ea9b113816ad4d836ef79f2f2adc144e3f9656c))

## [0.17.0](https://github.com/chalkos-dev/chalkos/compare/v0.16.0...v0.17.0) (2026-12-06)


### Features

* **lab:** node helpers, NTP and goPackage for flavors' e2e tests ([#292](https://github.com/chalkos-dev/chalkos/issues/292)) ([b4631a3](https://github.com/chalkos-dev/chalkos/commit/b4631a3e095605247f8253b59496e7ae60af3223))
* **lab:** public e2e harness and chalkos.lib.e2eCheck ([#287](https://github.com/chalkos-dev/chalkos/issues/287)) ([f3f04b0](https://github.com/chalkos-dev/chalkos/commit/f3f04b0145d34953eb1e7e55635c95065ed42a89))
* **nix:** kind groups for the project's flavors ([#289](https://github.com/chalkos-dev/chalkos/issues/289)) ([671140e](https://github.com/chalkos-dev/chalkos/commit/671140eab63dad04631702fdb395576d359cb862))
* **outputs:** render helpers for renderers in Go ([#285](https://github.com/chalkos-dev/chalkos/issues/285)) ([59157c6](https://github.com/chalkos-dev/chalkos/commit/59157c6f331af96681d9322db552c9771acc2169))
* **outputs:** the networkd renderer as a Go package ([#288](https://github.com/chalkos-dev/chalkos/issues/288)) ([b2dc87e](https://github.com/chalkos-dev/chalkos/commit/b2dc87e4122756f30ff59735d0d07482f828d0db))


### Bug Fixes

* **chalkctl:** a trial the node rolled back ends the run rolled back ([#291](https://github.com/chalkos-dev/chalkos/issues/291)) ([3fe716d](https://github.com/chalkos-dev/chalkos/commit/3fe716d8417151345e26faee4b6d5719cd0e4837))
* **deps:** Renovate's dependencyDashboard is a boolean ([#290](https://github.com/chalkos-dev/chalkos/issues/290)) ([2d63127](https://github.com/chalkos-dev/chalkos/commit/2d63127ecaacce65c8411fd1259a0432c4ee5a10))
* **release:** the release bot's identity is chalkos-releaser ([#293](https://github.com/chalkos-dev/chalkos/issues/293)) ([785ebb8](https://github.com/chalkos-dev/chalkos/commit/785ebb81300732ebaca0dd970ede33e794bcbe7e))

## [0.16.0](https://github.com/chalkos-dev/chalkos/compare/v0.15.0...v0.16.0) (2026-12-06)

This release refuses the files, images and nodes of v0.15 and earlier; fleets are set up again
with new fleet documents, `chalkctl gen secrets` and `chalkctl install`, as
[Releases](https://chalkos.dev/get-started/releases/) describes. chalkos no longer ships the
Kubernetes and router flavors: their images stay on v0.15, at `ghcr.io/trevex/chalkos`, until
[chalk8s](https://github.com/chalkos-dev/chalk8s) and [chalknos](https://github.com/chalkos-dev/chalknos)
publish their own. The repository, the Go module and the images move to `github.com/chalkos-dev/chalkos`
and `ghcr.io/chalkos-dev/chalkos`.


### ⚠ BREAKING CHANGES

* move to github.com/chalkos-dev/chalkos ([#283](https://github.com/chalkos-dev/chalkos/issues/283))
* **sdk:** remove orchestrationtest and chalkosLib.orchestrationTest ([#279](https://github.com/chalkos-dev/chalkos/issues/279))
* **chalkd:** delete the flavor plugin registry ([#269](https://github.com/chalkos-dev/chalkos/issues/269))
* **chalkd:** no flavor subcommands in chalkd ([#267](https://github.com/chalkos-dev/chalkos/issues/267))
* effects in place of flavor actions ([#266](https://github.com/chalkos-dev/chalkos/issues/266))
* **chalkd:** write hooks run under the node's change lock ([#260](https://github.com/chalkos-dev/chalkos/issues/260))
* install delivers no materials ([#259](https://github.com/chalkos-dev/chalkos/issues/259))
* flavor facts as a JSON file, no flavor part in the identity ([#258](https://github.com/chalkos-dev/chalkos/issues/258))
* **chalkctl:** config apply bootstraps and joins a cluster ([#257](https://github.com/chalkos-dev/chalkos/issues/257))
* **orchestration:** bootstrap, join, remove and revoke in the descriptor ([#255](https://github.com/chalkos-dev/chalkos/issues/255))
* **nix:** embedded objects and withheld kinds as credentials ([#253](https://github.com/chalkos-dev/chalkos/issues/253))
* **chalkd:** certificates of materials, leaves and declared files in Status ([#252](https://github.com/chalkos-dev/chalkos/issues/252))
* **orchestration:** rotations in the descriptor ([#251](https://github.com/chalkos-dev/chalkos/issues/251))
* **chalkd:** outputs replace the flavor's config writer ([#247](https://github.com/chalkos-dev/chalkos/issues/247))
* flavor status as facts hooks ([#245](https://github.com/chalkos-dev/chalkos/issues/245))
* a flavor checks deliveries through a hook ([#244](https://github.com/chalkos-dev/chalkos/issues/244))
* move the Kubernetes and router flavors out of chalkos ([#235](https://github.com/chalkos-dev/chalkos/issues/235))

### Features

* a flavor checks deliveries through a hook ([#244](https://github.com/chalkos-dev/chalkos/issues/244)) ([34d37ac](https://github.com/chalkos-dev/chalkos/commit/34d37ac741ae61e8215d9fe1f4d7d30af9efac66))
* **chalkctl:** config apply bootstraps and joins a cluster ([#257](https://github.com/chalkos-dev/chalkos/issues/257)) ([10c5cbd](https://github.com/chalkos-dev/chalkos/commit/10c5cbdd9a640e423a456cfe51577111738292a2))
* **chalkd:** certificates of materials, leaves and declared files in Status ([#252](https://github.com/chalkos-dev/chalkos/issues/252)) ([568998a](https://github.com/chalkos-dev/chalkos/commit/568998acf0ffb94300f316d201a710680081637e))
* **chalkd:** required units in the boot health check ([#263](https://github.com/chalkos-dev/chalkos/issues/263)) ([dca6c6b](https://github.com/chalkos-dev/chalkos/commit/dca6c6b5e64f55208a0e967c4a7776273165715f))
* **chalkd:** the node credential as a grant and public trust files ([#264](https://github.com/chalkos-dev/chalkos/issues/264)) ([ae46913](https://github.com/chalkos-dev/chalkos/commit/ae46913564e73e81f1f67655cddde99c7d687def))
* **chalkd:** write hooks run under the node's change lock ([#260](https://github.com/chalkos-dev/chalkos/issues/260)) ([265a7ac](https://github.com/chalkos-dev/chalkos/commit/265a7ac19717f646f5020209474aed613e2652cc))
* flavor status as facts hooks ([#245](https://github.com/chalkos-dev/chalkos/issues/245)) ([ccdcbbf](https://github.com/chalkos-dev/chalkos/commit/ccdcbbf1308fc9f200232be9250f3e010f8613ac))
* **hook:** program hooks learn their caller ([#241](https://github.com/chalkos-dev/chalkos/issues/241)) ([7bfa09d](https://github.com/chalkos-dev/chalkos/commit/7bfa09dba8791811c92a7019ee65df01cc0163df))
* install delivers no materials ([#259](https://github.com/chalkos-dev/chalkos/issues/259)) ([e75b595](https://github.com/chalkos-dev/chalkos/commit/e75b59521d99867bfc16ee9354592b211b4e57cc))
* **nix:** chalksim and chalkosLib.simulation ([#276](https://github.com/chalkos-dev/chalkos/issues/276)) ([08e1843](https://github.com/chalkos-dev/chalkos/commit/08e18430069d5d80a478eb8f7085a6b49a75a8fb))
* **nix:** embedded objects and withheld kinds as credentials ([#253](https://github.com/chalkos-dev/chalkos/issues/253)) ([3cf00cb](https://github.com/chalkos-dev/chalkos/commit/3cf00cb61b5387460cc3158e581368415d215a96))
* **nix:** materials for hook units ([#265](https://github.com/chalkos-dev/chalkos/issues/265)) ([a571936](https://github.com/chalkos-dev/chalkos/commit/a57193646b3a1f94c8a431c82786400521feed94))
* **orchestration:** bootstrap, join, remove and revoke in the descriptor ([#255](https://github.com/chalkos-dev/chalkos/issues/255)) ([bd3ccef](https://github.com/chalkos-dev/chalkos/commit/bd3cceff1c68248cb36d746e8b06368f77790661))
* **orchestration:** rotations in the descriptor ([#251](https://github.com/chalkos-dev/chalkos/issues/251)) ([f5a3e90](https://github.com/chalkos-dev/chalkos/commit/f5a3e907e69c58855962b682d41050cbf36e6a2b))
* **sdk:** sim built-in invariants and the progress watchdog ([#262](https://github.com/chalkos-dev/chalkos/issues/262)) ([6ef5dfb](https://github.com/chalkos-dev/chalkos/commit/6ef5dfb541b2489e7b227757416494a840d5775c))
* **sdk:** sim concurrent executors and several clusters ([#273](https://github.com/chalkos-dev/chalkos/issues/273)) ([532a787](https://github.com/chalkos-dev/chalkos/commit/532a78790f746b4a9ae29784b9976054a5a84bed))
* **sdk:** sim crash, stop, lease lapse and resume ([#272](https://github.com/chalkos-dev/chalkos/issues/272)) ([5bb48a5](https://github.com/chalkos-dev/chalkos/commit/5bb48a53f3e866489cf36f82f42a3b320c55c132))
* **sdk:** sim expectations and goldens ([#254](https://github.com/chalkos-dev/chalkos/issues/254)) ([be8c89f](https://github.com/chalkos-dev/chalkos/commit/be8c89f0bf11b9321b982c8f944cf88a0dfb9c4b))
* **sdk:** sim exploration with keyed seeded faults ([#274](https://github.com/chalkos-dev/chalkos/issues/274)) ([d60d21e](https://github.com/chalkos-dev/chalkos/commit/d60d21e674c0b52fd7684b61fbfd83ec0497d37a))
* **sdk:** sim hook models in CEL ([#256](https://github.com/chalkos-dev/chalkos/issues/256)) ([33739e7](https://github.com/chalkos-dev/chalkos/commit/33739e7a9898949cdd70a304d40561d2319bf547))
* **sdk:** sim scenarios from a real run record ([#281](https://github.com/chalkos-dev/chalkos/issues/281)) ([e8d9850](https://github.com/chalkos-dev/chalkos/commit/e8d9850372d5a25c95e6cba6d9a7410139fc9c90))
* **sdk:** sim scenarios: types, triggers, and one runner ([#246](https://github.com/chalkos-dev/chalkos/issues/246)) ([11cf8d1](https://github.com/chalkos-dev/chalkos/commit/11cf8d19782147efcb3382e0a171da9a7d18b97d))
* **sdk:** sim shrinking to a scenario file, and the crash sweep ([#275](https://github.com/chalkos-dev/chalkos/issues/275)) ([6e59651](https://github.com/chalkos-dev/chalkos/commit/6e59651c317b8f53c6948d9a07d5caf6e0ae1354))
* **sdk:** sim triggers for runs, answers, health and faults ([#250](https://github.com/chalkos-dev/chalkos/issues/250)) ([95337a2](https://github.com/chalkos-dev/chalkos/commit/95337a258afec3fbe403fd956451cad545ebb189))
* **sdk:** simnode boot time, fall back, boot hang and seeded call latency ([#240](https://github.com/chalkos-dev/chalkos/issues/240)) ([7bfbebe](https://github.com/chalkos-dev/chalkos/commit/7bfbebe6a00fae7ba81ce3d14955fa42809bbb93))
* **sdk:** simnode executor views and crash cut-off ([#242](https://github.com/chalkos-dev/chalkos/issues/242)) ([e52dc61](https://github.com/chalkos-dev/chalkos/commit/e52dc614cbf299f18bb336fdfcab7a192428874a))


### Bug Fixes

* **engine:** say the cluster health line before waking its waiters ([#261](https://github.com/chalkos-dev/chalkos/issues/261)) ([10d9680](https://github.com/chalkos-dev/chalkos/commit/10d968098f45ac5e4b7ac693294959fd2e35498c))


### Performance Improvements

* **engine:** build descriptor variables once per read of the nodes ([#236](https://github.com/chalkos-dev/chalkos/issues/236)) ([b9528af](https://github.com/chalkos-dev/chalkos/commit/b9528af35c67f3ab6818d10c955a15101ebedcf0))


### Miscellaneous Chores

* move to github.com/chalkos-dev/chalkos ([#283](https://github.com/chalkos-dev/chalkos/issues/283)) ([75f3040](https://github.com/chalkos-dev/chalkos/commit/75f3040fe3af6f4ad1b63181fabb6d3fba870188))


### Code Refactoring

* **chalkd:** delete the flavor plugin registry ([#269](https://github.com/chalkos-dev/chalkos/issues/269)) ([e2b1b47](https://github.com/chalkos-dev/chalkos/commit/e2b1b47455f389b616e482428e09d7efc4581ab8))
* **chalkd:** no flavor subcommands in chalkd ([#267](https://github.com/chalkos-dev/chalkos/issues/267)) ([e518cba](https://github.com/chalkos-dev/chalkos/commit/e518cba3c5633ed003c3e07475a9bf266b55b9c4))
* **chalkd:** outputs replace the flavor's config writer ([#247](https://github.com/chalkos-dev/chalkos/issues/247)) ([6b14b4e](https://github.com/chalkos-dev/chalkos/commit/6b14b4eb7724a25edeeae42d479f45d6b7db35b1))
* effects in place of flavor actions ([#266](https://github.com/chalkos-dev/chalkos/issues/266)) ([ea8ae67](https://github.com/chalkos-dev/chalkos/commit/ea8ae675d385017395c981eb5194277f60789505))
* flavor facts as a JSON file, no flavor part in the identity ([#258](https://github.com/chalkos-dev/chalkos/issues/258)) ([83efd97](https://github.com/chalkos-dev/chalkos/commit/83efd97e1394b4ef149bb1ba2fc05ef0a582131a))
* move the Kubernetes and router flavors out of chalkos ([#235](https://github.com/chalkos-dev/chalkos/issues/235)) ([2ac0d31](https://github.com/chalkos-dev/chalkos/commit/2ac0d31f199188725b094b5214a80c4df86d0eee))
* **sdk:** remove orchestrationtest and chalkosLib.orchestrationTest ([#279](https://github.com/chalkos-dev/chalkos/issues/279)) ([0374029](https://github.com/chalkos-dev/chalkos/commit/0374029fac82879405e6538c9087865d9ccbf271))

## [0.15.0](https://github.com/trevex/chalkos/compare/v0.14.2...v0.15.0) (2026-12-06)


### ⚠ BREAKING CHANGES

* fleet revocation and the trust generation ([#232](https://github.com/trevex/chalkos/issues/232))
* rotations by material, one record per cluster ([#225](https://github.com/trevex/chalkos/issues/225))
* the Endpoint kind ([#222](https://github.com/trevex/chalkos/issues/222))
* one node CA per cluster ([#221](https://github.com/trevex/chalkos/issues/221))
* generic material delivery ([#220](https://github.com/trevex/chalkos/issues/220))
* secrets version 4 and declared materials ([#219](https://github.com/trevex/chalkos/issues/219))
* fleet documents ([#216](https://github.com/trevex/chalkos/issues/216))
* error reasons with domains ([#205](https://github.com/trevex/chalkos/issues/205))
* open the flavor registries ([#204](https://github.com/trevex/chalkos/issues/204))
* one flavor contract in pkg/sdk/flavor ([#203](https://github.com/trevex/chalkos/issues/203))
* rename layer to flavor ([#202](https://github.com/trevex/chalkos/issues/202))

### Features

* **chalkctl:** fence every mutating command ([#209](https://github.com/trevex/chalkos/issues/209)) ([b7a2c7c](https://github.com/trevex/chalkos/commit/b7a2c7cf311cee122c9d0176187e610fc0ca08f1))
* **chalkctl:** flavor commands ([#228](https://github.com/trevex/chalkos/issues/228)) ([7f35506](https://github.com/trevex/chalkos/commit/7f35506596a64227a7c040aa4d2c96f7d2a1e337))
* **chalkctl:** run records, --resume and runs describe ([#213](https://github.com/trevex/chalkos/issues/213)) ([9c9a342](https://github.com/trevex/chalkos/commit/9c9a34279533e5131adcfed6ea6be31bae772189))
* **chalkd:** fencing tokens ([#208](https://github.com/trevex/chalkos/issues/208)) ([3e249ee](https://github.com/trevex/chalkos/commit/3e249eed1a177e18d53eea705b1fda9480c94844))
* **chalkd:** HookService ([#215](https://github.com/trevex/chalkos/issues/215)) ([5298ae6](https://github.com/trevex/chalkos/commit/5298ae6d79d5780a5dde5b5f29e10d1119534ce1))
* **chalkd:** node health hooks ([#226](https://github.com/trevex/chalkos/issues/226)) ([821f00d](https://github.com/trevex/chalkos/commit/821f00d4c0d2f4ad0897261df07a1f5bad72c8e8))
* cluster health, settle and paused runs ([#224](https://github.com/trevex/chalkos/issues/224)) ([2569e1b](https://github.com/trevex/chalkos/commit/2569e1bffb789b7781f9b4f6106297daa3a4d685))
* error reasons with domains ([#205](https://github.com/trevex/chalkos/issues/205)) ([371fe68](https://github.com/trevex/chalkos/commit/371fe68b1bc2e5dc520437377d3dca62d555567a))
* fleet documents ([#216](https://github.com/trevex/chalkos/issues/216)) ([07b1139](https://github.com/trevex/chalkos/commit/07b11398596875b05b863bf40ab3ffa69bc33da0))
* fleet revocation and the trust generation ([#232](https://github.com/trevex/chalkos/issues/232)) ([c6cc34d](https://github.com/trevex/chalkos/commit/c6cc34db269f326537716b59de0513544d133b51))
* generic material delivery ([#220](https://github.com/trevex/chalkos/issues/220)) ([779bf8d](https://github.com/trevex/chalkos/commit/779bf8d196d86c03baf8c2195d48c409f95f8293))
* **hook:** hook protocol and the Go SDK ([#214](https://github.com/trevex/chalkos/issues/214)) ([c171f0f](https://github.com/trevex/chalkos/commit/c171f0f49896581bb3274d5dce95d66671889ed7))
* **nix:** chalkos.hooks and chalkos.orchestration ([#218](https://github.com/trevex/chalkos/issues/218)) ([733cf3a](https://github.com/trevex/chalkos/commit/733cf3acd5c2f189e7b7f43bdeff8f4ceaa47ce9))
* **nix:** orchestrationTest ([#231](https://github.com/trevex/chalkos/issues/231)) ([90cc93a](https://github.com/trevex/chalkos/commit/90cc93aac79a72dcb4e3a6e21a6c9d711831defa))
* **nix:** public cel, exampleTests and rootNoCaps ([#206](https://github.com/trevex/chalkos/issues/206)) ([124b0ca](https://github.com/trevex/chalkos/commit/124b0cabaafe9e11b865eb6dc8f1b96281a71543))
* one node CA per cluster ([#221](https://github.com/trevex/chalkos/issues/221)) ([0c0f021](https://github.com/trevex/chalkos/commit/0c0f02174e2cf15b5a512b458a769e23233cf4d8))
* open the flavor registries ([#204](https://github.com/trevex/chalkos/issues/204)) ([aa21683](https://github.com/trevex/chalkos/commit/aa21683b03a5d84b98fb666849ce387a8d5295e3))
* rotations by material, one record per cluster ([#225](https://github.com/trevex/chalkos/issues/225)) ([ea6486c](https://github.com/trevex/chalkos/commit/ea6486cb6da9c145f7c00638c1122b1f2e585fb1))
* rotations wait for units still on old credentials ([#227](https://github.com/trevex/chalkos/issues/227)) ([020f43f](https://github.com/trevex/chalkos/commit/020f43fb9642f0f57abbc876b4ef2d583d1f17dc))
* **sdk:** intermediate configs in stages ([#230](https://github.com/trevex/chalkos/issues/230)) ([d6aed8c](https://github.com/trevex/chalkos/commit/d6aed8cc5ac8a1e6306d3fddb57d957d6ad0b362))
* **sdk:** orchestration engine ([#210](https://github.com/trevex/chalkos/issues/210)) ([9aab084](https://github.com/trevex/chalkos/commit/9aab084b6cb419453d4bc8a58b6567ba02b4def4))
* **sdk:** stages from a plan hook ([#229](https://github.com/trevex/chalkos/issues/229)) ([88bb702](https://github.com/trevex/chalkos/commit/88bb702bcc7a4e5594747b089bd0ba6e0a77cc99))
* **sdk:** the engine runs descriptors ([#223](https://github.com/trevex/chalkos/issues/223)) ([6a4e339](https://github.com/trevex/chalkos/commit/6a4e339c13160fcf5bd9410ce5082c31022dee59))
* secrets version 4 and declared materials ([#219](https://github.com/trevex/chalkos/issues/219)) ([2e7568f](https://github.com/trevex/chalkos/commit/2e7568f17eb7986d8a198c1739e51fa953f04997))
* the Endpoint kind ([#222](https://github.com/trevex/chalkos/issues/222)) ([be66665](https://github.com/trevex/chalkos/commit/be666653135a51eb41ce68f043f3dc8cdee47e19))


### Bug Fixes

* deflake lock waits, hook timeouts, trial errors and two tests ([#233](https://github.com/trevex/chalkos/issues/233)) ([8021eee](https://github.com/trevex/chalkos/commit/8021eee53a7ac6d6f083821f8eb237832a1f6f8f))


### Code Refactoring

* one flavor contract in pkg/sdk/flavor ([#203](https://github.com/trevex/chalkos/issues/203)) ([d2023c8](https://github.com/trevex/chalkos/commit/d2023c84cbbf26f7fd7128e78c52fb768dccf897))
* rename layer to flavor ([#202](https://github.com/trevex/chalkos/issues/202)) ([a432f25](https://github.com/trevex/chalkos/commit/a432f251d7b65c86d91ccb128f9bde462221876a))

## [0.14.2](https://github.com/trevex/chalkos/compare/v0.14.1...v0.14.2) (2026-12-02)


### Dependencies

* update kubernetes 1.35 to v1.35.11 ([#193](https://github.com/trevex/chalkos/issues/193)) ([b2101e7](https://github.com/trevex/chalkos/commit/b2101e75497df6ad0361bda5b4319eea712e9118))
* update kubernetes 1.36 to v1.36.7 ([#194](https://github.com/trevex/chalkos/issues/194)) ([94b795f](https://github.com/trevex/chalkos/commit/94b795fa4a88b92012ebf69a1d41dce81540faa1))
* update kubernetes 1.37 to v1.37.3 ([#195](https://github.com/trevex/chalkos/issues/195)) ([6427bee](https://github.com/trevex/chalkos/commit/6427bee4a55eb973ed4acc320972a3d0f9b3a5ae))
* update module google.golang.org/grpc to v1.85.0 ([#196](https://github.com/trevex/chalkos/issues/196)) ([f00248f](https://github.com/trevex/chalkos/commit/f00248f4a65ab06ebbabd02ebb4526d086373330))
* update the flake inputs ([#199](https://github.com/trevex/chalkos/issues/199)) ([a666887](https://github.com/trevex/chalkos/commit/a6668878cabbd79df86952f754078b0cd9e7b13c))

## [0.14.1](https://github.com/trevex/chalkos/compare/v0.14.0...v0.14.1) (2026-11-29)


### Bug Fixes

* **kubernetes:** compare the token lifetime's seconds before they overflow a duration ([#189](https://github.com/trevex/chalkos/issues/189)) ([c2c9422](https://github.com/trevex/chalkos/commit/c2c9422aa4383e1ad0a89a2b0f057f69e6045077))

## [0.14.0](https://github.com/trevex/chalkos/compare/v0.13.0...v0.14.0) (2026-11-29)


### Features

* **kubernetes:** cap service-account token lifetimes and wait for them before removing the old key ([#187](https://github.com/trevex/chalkos/issues/187)) ([00f3d38](https://github.com/trevex/chalkos/commit/00f3d3880d251388972daeb5ff013b7cc0881d09))

## [0.13.0](https://github.com/trevex/chalkos/compare/v0.12.0...v0.13.0) (2026-11-29)


### Features

* **sdk:** run rotations one step at a time through a secrets store ([#185](https://github.com/trevex/chalkos/issues/185)) ([512d782](https://github.com/trevex/chalkos/commit/512d7824b4417ba6e47aef141688cbaf81575b37))

## [0.12.0](https://github.com/trevex/chalkos/compare/v0.11.0...v0.12.0) (2026-11-28)


### Features

* **kubernetes:** hand etcd's leadership off before removals and report each static pod ([#183](https://github.com/trevex/chalkos/issues/183)) ([f688908](https://github.com/trevex/chalkos/commit/f6889085a9f5de7d751f884ada92c0f5072cf94f))

## [0.11.0](https://github.com/trevex/chalkos/compare/v0.10.0...v0.11.0) (2026-11-28)


### Features

* mark kind fields fixed per node and held alike across a cluster ([#181](https://github.com/trevex/chalkos/issues/181)) ([1c418eb](https://github.com/trevex/chalkos/commit/1c418eb9fab774390de109af603ad81bd894ec59))

## [0.10.0](https://github.com/trevex/chalkos/compare/v0.9.0...v0.10.0) (2026-11-27)


### Features

* **kubernetes:** revoked nodes expire, prune after rotations and report the list's fill ([#179](https://github.com/trevex/chalkos/issues/179)) ([5efca4e](https://github.com/trevex/chalkos/commit/5efca4e3d16c9956e7952c0d73a78bda1f1894e0))

## [0.9.0](https://github.com/trevex/chalkos/compare/v0.8.0...v0.9.0) (2026-11-27)


### Features

* publish a KubeVirt containerDisk of every KVM image ([#177](https://github.com/trevex/chalkos/issues/177)) ([57dc473](https://github.com/trevex/chalkos/commit/57dc473d50657771a71240b6a70bb5261f7b339b))

## [0.8.0](https://github.com/trevex/chalkos/compare/v0.7.2...v0.8.0) (2026-11-27)


### ⚠ BREAKING CHANGES

* typed error reasons, one wording of transport errors, and Status that degrades per section ([#171](https://github.com/trevex/chalkos/issues/171))
* **chalkctl:** -o json and cluster status, grouped help, wait states and release warnings ([#167](https://github.com/trevex/chalkos/issues/167))
* strict Nix/Go contract: strict definition files, argv lists, one home per check, shared constants ([#166](https://github.com/trevex/chalkos/issues/166))
* **chalkctl:** scripts pass --yes to the commands that confirm, and each meaning of --force has a flag of its own.

### Features

* actionable rule, render and kind errors; Nix helpers (trimPackage, usr links, hardening checks, Kubernetes features) ([#170](https://github.com/trevex/chalkos/issues/170)) ([658a1b8](https://github.com/trevex/chalkos/commit/658a1b8c6037acec5f86f5596e7feebc86352a92))
* **chalkctl:** -o json and cluster status, grouped help, wait states and release warnings ([#167](https://github.com/trevex/chalkos/issues/167)) ([5f74bb4](https://github.com/trevex/chalkos/commit/5f74bb45555d0c7af56e88107c1cc6cdc8be9b48))
* **chalkctl:** confirm destructive commands and rename the meanings of --force ([#163](https://github.com/trevex/chalkos/issues/163)) ([940306f](https://github.com/trevex/chalkos/commit/940306f37f02a7b92230c7b9093bf131d2605b3e))
* fail-safe unit sandboxes, a unit-sandbox image check and public presets ([#162](https://github.com/trevex/chalkos/issues/162)) ([d1e4cea](https://github.com/trevex/chalkos/commit/d1e4ceab4738e412fb772ed291efd8c52e41b92d))
* **sdk:** a Go SDK for chalkctl and Cluster API providers, and in-place install from a registry ([#172](https://github.com/trevex/chalkos/issues/172)) ([0a4c84f](https://github.com/trevex/chalkos/commit/0a4c84f304e1a8f76e6d1a5634aff803524df475))
* strict Nix/Go contract: strict definition files, argv lists, one home per check, shared constants ([#166](https://github.com/trevex/chalkos/issues/166)) ([7707235](https://github.com/trevex/chalkos/commit/7707235b1e74b932834e38e31f5ed721d951f741))
* typed error reasons, one wording of transport errors, and Status that degrades per section ([#171](https://github.com/trevex/chalkos/issues/171)) ([f1ed3af](https://github.com/trevex/chalkos/commit/f1ed3afa7e6529c660c3767e2c1194c192f90bba))


### Bug Fixes

* allow opening brackets in module paths ([#174](https://github.com/trevex/chalkos/issues/174)) ([ab78bc7](https://github.com/trevex/chalkos/commit/ab78bc78631085be69bb2a493123734fcbf08bee))
* keep the repository's paths valid in a Go module ([#173](https://github.com/trevex/chalkos/issues/173)) ([46f2752](https://github.com/trevex/chalkos/commit/46f275276f65a3a5fb980487a429b2315ec47c60))
* one sandbox for renderers, diagnostics, facts and the image checker; per-client stream and diagnostic slots ([#161](https://github.com/trevex/chalkos/issues/161)) ([da3aab4](https://github.com/trevex/chalkos/commit/da3aab4586c12b5883061e0fb63e63c1d3b20ebc))

## [0.7.2](https://github.com/trevex/chalkos/compare/v0.7.1...v0.7.2) (2026-11-26)


### Bug Fixes

* **chalkctl:** held-node remedy, SIGTERM, and --address help ([#153](https://github.com/trevex/chalkos/issues/153)) ([1935930](https://github.com/trevex/chalkos/commit/19359308ecbe51ef48f9d973f8a9b2114d64cff2))
* **chalkd:** bound change locks and diagnostic slots, and drain on stop ([#155](https://github.com/trevex/chalkos/issues/155)) ([2a02956](https://github.com/trevex/chalkos/commit/2a029569910d719d87dfeb44e75a2640b67bbe7e))
* check documents renderers, one CEL limit at the schema's bounds, read-only $OUT under Direct ([#156](https://github.com/trevex/chalkos/issues/156)) ([1ac89ce](https://github.com/trevex/chalkos/commit/1ac89cecfd67c648cb760edbb6ffc37d756c0175))
* disk identity, local leave finish, refused deliveries, API codes and Routes ([#154](https://github.com/trevex/chalkos/issues/154)) ([a3d6623](https://github.com/trevex/chalkos/commit/a3d6623b680c5af547a0c870f293e9951c107099))

## [0.7.1](https://github.com/trevex/chalkos/compare/v0.7.0...v0.7.1) (2026-11-23)


### Bug Fixes

* **client:** name the node when its own deadline ends the call first ([#149](https://github.com/trevex/chalkos/issues/149)) ([5ca6340](https://github.com/trevex/chalkos/commit/5ca6340ea51ef49f47808f657d33883fbfcaad29))


### Dependencies

* update the flake inputs ([#148](https://github.com/trevex/chalkos/issues/148)) ([6a55c8d](https://github.com/trevex/chalkos/commit/6a55c8dddace51127a9515f2a3358dc82f626f8b))

## [0.7.0](https://github.com/trevex/chalkos/compare/v0.6.0...v0.7.0) (2026-11-22)


### Features

* **kubernetes:** sign kubelet serving certificates with a CA of their own ([#136](https://github.com/trevex/chalkos/issues/136)) ([8ed39cf](https://github.com/trevex/chalkos/commit/8ed39cf08cf5a1d862cab8e13c543fd8e8715a10))
* start FRR only with a BGPSpeaker, narrow BFD and cap renderers ([#139](https://github.com/trevex/chalkos/issues/139)) ([7e4512e](https://github.com/trevex/chalkos/commit/7e4512e8412059f8c0048ae8194f714fe24a6686))


### Bug Fixes

* read the node's refusal behind a closed connection and stop the etcd join flake ([#141](https://github.com/trevex/chalkos/issues/141)) ([5f6d808](https://github.com/trevex/chalkos/commit/5f6d8083369b472ca5844b0391fd3ffd3d982764))
* resilience fixes from the November review ([#138](https://github.com/trevex/chalkos/issues/138)) ([933a366](https://github.com/trevex/chalkos/commit/933a3666fc325b6b3a6d13c757d9dab4fdb5b2ad))
* security fixes from the November review ([#134](https://github.com/trevex/chalkos/issues/134)) ([3e05e88](https://github.com/trevex/chalkos/commit/3e05e888012c3c237c94e44547698839d28784c0))

## [0.6.0](https://github.com/trevex/chalkos/compare/v0.5.0...v0.6.0) (2026-11-22)


### Features

* **kubernetes:** add the longhorn feature with iscsid, the NFS client and host tools ([#80](https://github.com/trevex/chalkos/issues/80)) ([31f99c3](https://github.com/trevex/chalkos/commit/31f99c366124f163a940e48aaa6a48b34da3dc5f))
* **kubernetes:** add the nvidia feature for the GPU operator's host-driver mode ([#82](https://github.com/trevex/chalkos/issues/82)) ([dbe6875](https://github.com/trevex/chalkos/commit/dbe68754ba010ec899622d4191a29bb141c9f652))
* **kubernetes:** carry Ceph's and KubeVirt's kernel modules by default ([#79](https://github.com/trevex/chalkos/issues/79)) ([2ae630d](https://github.com/trevex/chalkos/commit/2ae630d7af7779db8ec265be7fa02ac5a2a96623))
* **kubernetes:** link /lib/modules to the image's modules and add host tools below /usr ([#78](https://github.com/trevex/chalkos/issues/78)) ([dc95b59](https://github.com/trevex/chalkos/commit/dc95b5975a7348724127f3f63272a94a345b5bfb))
* **node:** load kernel modules from the image alone ([#76](https://github.com/trevex/chalkos/issues/76)) ([6f41a9e](https://github.com/trevex/chalkos/commit/6f41a9e1711a41e05fd3c7426d452869beb63220))

## [0.5.0](https://github.com/trevex/chalkos/compare/v0.4.0...v0.5.0) (2026-11-21)


### Features

* **node:** fail the build when a shell enters a node image ([#69](https://github.com/trevex/chalkos/issues/69)) ([b720109](https://github.com/trevex/chalkos/commit/b7201094306cb4bb160145e1bff479a6ba433e63))
* **node:** keep chalkos's units and the router's daemons from running programs outside the store ([#75](https://github.com/trevex/chalkos/issues/75)) ([69b0640](https://github.com/trevex/chalkos/commit/69b064058f1a6f65a06f40009be0c426753e559a))
* **node:** mount writable file systems noexec ([#70](https://github.com/trevex/chalkos/issues/70)) ([ed18d56](https://github.com/trevex/chalkos/commit/ed18d5640d117bb9d492f7716b305ba098ed86fe))
* **router:** run the layer's unit scripts as chalkd subcommands ([#68](https://github.com/trevex/chalkos/issues/68)) ([5725cd9](https://github.com/trevex/chalkos/commit/5725cd9edcf69f3eed32910a5fe424cfaeee3362))


### Bug Fixes

* **client:** report a connection the node reset as unavailable ([#73](https://github.com/trevex/chalkos/issues/73)) ([f1aac0f](https://github.com/trevex/chalkos/commit/f1aac0f17aeeed2691fea0a5ef1f1c2afee563fe))
* **node:** check that the console keymap loads without a shell ([#72](https://github.com/trevex/chalkos/issues/72)) ([973c6eb](https://github.com/trevex/chalkos/commit/973c6eb079ee5d5326ea064925a05fa3f1c2bef7))
* **router:** keep the delegated prefixes' records and their staging directory on one mount ([#74](https://github.com/trevex/chalkos/issues/74)) ([44e266f](https://github.com/trevex/chalkos/commit/44e266f898f038ef4481cbb812385bc5704dca13))

## [0.4.0](https://github.com/trevex/chalkos/compare/v0.3.2...v0.4.0) (2026-11-21)


### ⚠ BREAKING CHANGES

* **outputs:** chalkos.outputs.<name>.check takes a program, not shell lines. Replace a check such as   check = "${bird}/bin/bird -p -c $OUT/bird.conf"; with   check = chalkosLib.check.run [ "${bird}/bin/bird" "-p" "-c" "$OUT/bird.conf" ]; a loop over files with chalkosLib.check.each "*.conf" [ ... "$FILE" ], and anything else with a program of your own, such as a pkgs.writeShellScript that sets PATH itself, since the check's PATH holds no coreutils, grep or sed any more.

### Features

* **frr:** run FRR's daemons as chalkos units, without watchfrr or a shell ([#65](https://github.com/trevex/chalkos/issues/65)) ([1da8b00](https://github.com/trevex/chalkos/commit/1da8b00c32038a0700c952aa8d33ea7dd9376f72))
* **kubernetes:** run the layer's unit scripts as chalkd subcommands ([#66](https://github.com/trevex/chalkos/issues/66)) ([41eff81](https://github.com/trevex/chalkos/commit/41eff81e9960fff0554cbc5ee5db451b01c61b2b))
* **lib:** give every image its SBOM ([#59](https://github.com/trevex/chalkos/issues/59)) ([111a9a8](https://github.com/trevex/chalkos/commit/111a9a8b454b583fed90f2d70ac98f91eb422d48))
* **node:** activate images without a shell ([#62](https://github.com/trevex/chalkos/issues/62)) ([b200bf2](https://github.com/trevex/chalkos/commit/b200bf2830aed512d04bbae6ddb14323375bb14c))
* **node:** run the common unit scripts as chalkd subcommands ([#64](https://github.com/trevex/chalkos/issues/64)) ([bbabaa0](https://github.com/trevex/chalkos/commit/bbabaa08379de5b8b5e844eb0ac62f617b5a59a9))
* **outputs:** run an output's check as a program ([#63](https://github.com/trevex/chalkos/issues/63)) ([2361a2e](https://github.com/trevex/chalkos/commit/2361a2ed08022af4b87329eaf9f26c4b6925c6b5))


### Bug Fixes

* **kubernetes:** let CNI DaemonSets install their plugins ([#61](https://github.com/trevex/chalkos/issues/61)) ([2a7048b](https://github.com/trevex/chalkos/commit/2a7048b48fc4d552ad2f4de92f47fccb499a88f6))

## [0.3.2](https://github.com/trevex/chalkos/compare/v0.3.1...v0.3.2) (2026-11-21)


### Bug Fixes

* **rules:** keep the rules' cost estimates on cel-go 0.33 and update the vendor hash ([#54](https://github.com/trevex/chalkos/issues/54)) ([b112e1c](https://github.com/trevex/chalkos/commit/b112e1cec20a946357648a93cab01619d6fa4623))


### Dependencies

* update the go modules ([dae95ee](https://github.com/trevex/chalkos/commit/dae95ee30c5e002f3582cf6f929d51228babe84c))
* upgrade bubbletea and lipgloss to v2 ([45d75a2](https://github.com/trevex/chalkos/commit/45d75a2d9a343b4e70a8006a8981eaf3ad375290))
* upgrade connect to v2 ([dc92600](https://github.com/trevex/chalkos/commit/dc92600f9a77ffa04d4aaa6f3d2a31846b28dee6))
* upgrade go.yaml.in/yaml to v4 ([c326195](https://github.com/trevex/chalkos/commit/c326195d7f82f88ec577e4b33f50bed452d1fe53))

## [0.3.1](https://github.com/trevex/chalkos/compare/v0.3.0...v0.3.1) (2026-11-20)


### Bug Fixes

* **installer:** leave the CD-ROM's loop device to systemd ([#42](https://github.com/trevex/chalkos/issues/42)) ([33c27e2](https://github.com/trevex/chalkos/commit/33c27e2f1fd9bcbece6c83cb802261b64591e166))
* **release:** give the programs' SBOMs a serial number so they can be attested ([#40](https://github.com/trevex/chalkos/issues/40)) ([5ea5b21](https://github.com/trevex/chalkos/commit/5ea5b21cf653e8e89c293f20be561b7abe61a702))

## [0.3.0](https://github.com/trevex/chalkos/compare/v0.2.2...v0.3.0) (2026-11-20)


### Features

* **release:** publish SBOMs of the images and programs ([#37](https://github.com/trevex/chalkos/issues/37)) ([561aa04](https://github.com/trevex/chalkos/commit/561aa04f0baaef7d6b7cce191313df9843cf14b8))


### Bug Fixes

* **deps:** update the Go modules with vulnerabilities chalkos calls ([61f9ff5](https://github.com/trevex/chalkos/commit/61f9ff5644d4ad10af07c87a650c2e350ab94850))
* **deps:** update the vendor hash for the merged module updates ([#39](https://github.com/trevex/chalkos/issues/39)) ([0afd247](https://github.com/trevex/chalkos/commit/0afd247a98b463dac0c8e53c21116a227324bd30))

## [0.2.2](https://github.com/trevex/chalkos/compare/v0.2.1...v0.2.2) (2026-11-20)


### Bug Fixes

* **docs:** name the v0.2.1 images in the quick starts' lab output ([08e520b](https://github.com/trevex/chalkos/commit/08e520b98a1db64d8316b7377c4a04bc25c53f6b))

## [0.2.1](https://github.com/trevex/chalkos/compare/v0.2.0...v0.2.1) (2026-11-20)


### Bug Fixes

* **templates:** name the v0.2.0 images in the lab templates ([c5ed227](https://github.com/trevex/chalkos/commit/c5ed227f57ab7cedaad7cc7c3cd58b375e0e5738))

## [0.2.0](https://github.com/trevex/chalkos/compare/v0.1.0...v0.2.0) (2026-11-20)


### Features

* **chalkctl:** add image pull, which writes an image from a registry into a directory ([261cde5](https://github.com/trevex/chalkos/commit/261cde5cd43fd952695aa6e6403a8a8333fd87d3))
* **fatfs:** format, read and write a FAT file system at an offset in a file ([17a3331](https://github.com/trevex/chalkos/commit/17a3331c45ea223b3d9b5999db2412bda5404347))
* **gpt:** write the GPT of a disk image ([cc96c7b](https://github.com/trevex/chalkos/commit/cc96c7bc31cf2677a328019fdafa3e3daedb9052))
* **imagepull:** give a pulled disk image repart's identifiers and the same bytes on every pull, and name missing mtools before fetching ([57ccb42](https://github.com/trevex/chalkos/commit/57ccb425924567be7fcb94c052bef4182862898b))
* **imagepull:** pull a chalkos image into an image directory or its OCI layout ([ea2acb6](https://github.com/trevex/chalkos/commit/ea2acb61f50213045dc6dd13d992533245073d96))
* **secureboot:** sign boot loaders and UKIs in Go instead of with sbsign ([ea334c0](https://github.com/trevex/chalkos/commit/ea334c0408770bc1815e4cc2a2eb6e3d29572b8e))

## 0.1.0 (2026-11-20)


### Features

* **release:** publish each release with release-please and a release workflow ([054973f](https://github.com/trevex/chalkos/commit/054973f7f94562a71999bbf46977ea1a3486885c))
* **templates:** pin the templates' and examples' chalkos input to the release's tag ([0607735](https://github.com/trevex/chalkos/commit/060773596f4a93e57db1ac525c4d41dec0e5e5da))


### Bug Fixes

* **release:** keep IP addresses out of the blocks release-please versions ([affce74](https://github.com/trevex/chalkos/commit/affce7420204ed247f6dd8206064b8fe1c2b03d8))
