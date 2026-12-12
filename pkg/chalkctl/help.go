package chalkctl

// The long descriptions and examples of chalkctl's commands, which its help and the generated
// reference pages show. They are kept together so they read as one text: each command's long
// description and its examples, in the order of the command tree.

const rootLong = `chalkctl installs and operates the nodes of chalkos clusters. It reads the clusters from cluster
files, which name each cluster, its nodes, their addresses, images and config files: the file or
folder --file names, else the context's, else chalkos.yaml in the current directory. A command runs
on one cluster: the one -c/--cluster names, else the context's unless --file is given, else the
cluster files' only cluster. A node of another cluster is refused. It talks to chalkd on each node
over mutual TLS, and never builds or signs images.

A context names cluster files, a cluster, and a client file or secrets file for it, in
$XDG_CONFIG_HOME/chalkos/config.yaml; chalkctl context manages them. The context in effect is the
one --context names, else the one $CHALKOSCONTEXT names, else the current one, unless chalkos.yaml
in the current directory is other cluster files than the current context's: then that file
applies, and the current context does not.

Commands authenticate with the cluster's secrets file, which holds every CA key and which --secrets
or the Cluster's spec.secrets.file.path names, or with a client file of the admin, operator or reader
role, which chalkctl client new writes. Each command's help says which it takes. A command that
accepts both takes --client or --secrets, not both, else the client file of the context in effect,
else its secrets file, when the context's cluster is the command's; else the credentials of the one
context of the command's cluster files and cluster; else the Cluster's secrets file. A command that
needs the secrets file takes the context's secrets file before the Cluster's.

A command's flags go after its name, anywhere among its arguments, and -- ends them: every
argument after it is read as a positional argument.`

const rootExample = `  # Generate the cluster's secrets and install a node.
  chalkctl gen secrets --cluster lab --recipient age1...
  chalkctl install node1 --secrets lab.age \
    --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

  # Run the next commands on the cluster prod of cluster files of several clusters.
  chalkctl context set prod --file chalkos.yaml --cluster prod --secrets prod.age
  chalkctl context use prod
  chalkctl status`

const genLong = `Generates the files a cluster starts from.`

const genExample = `  chalkctl gen secrets --cluster lab --plaintext`

const genSecretsLong = `Generates the secrets file of the cluster -c/--cluster names, else of the context's, which the
cluster files must declare, once: its cluster CA, the node issuer under it, the secret
that its nodes' recovery keys derive from, its signed lists, and, when the cluster files hold the
Cluster, the materials its images declare. The Cluster gives the flavor, else --flavor does. An
image not built yet declares nothing until it is: build the images, then run chalkctl secrets sync,
which adds what they declare. The secrets go to <cluster>.age, encrypted to the age recipients
--recipient gives (age public keys, SSH public keys or age plugin recipients), or with --plaintext
to <cluster>.json unencrypted. The public half, the cluster CA's and the node issuer's certificates,
goes to <cluster>.pub.json, or to --public-out. See https://chalkos.dev/operate/secrets/.

The command refuses to overwrite any of these files, because new secrets would lock out every
installed node. With --out - the secrets file goes to standard output, for a secret manager to
keep, the public half to --public-out, which --out - needs, and the command's messages to standard
error.`

const genSecretsExample = `  # Encrypt the secrets of the cluster prod to an age key and an SSH key.
  chalkctl gen secrets --cluster prod \
    --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
    --recipient "$(cat ~/.ssh/id_ed25519.pub)"

  # Write lab.json unencrypted, kept out of version control.
  chalkctl gen secrets --cluster lab --plaintext

  # Hand the encrypted secrets to a secret manager, which supplies them later with --secrets -.
  chalkctl gen secrets --cluster prod \
    --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
    --out - --public-out prod.pub.json | pass insert --multiline chalkos/prod`

const secretsLong = `Keeps the secrets file in step with the cluster files and with the materials their images
declare in their secrets.json.`

const secretsExample = `  chalkctl secrets sync
  chalkctl secrets prune --cluster lab`

const secretsSyncLong = `Generates every material the images of the cluster's pools declare that the cluster's secrets file
lacks. The cluster is the one -c/--cluster names, else the context's, else the
cluster files' only cluster, and the secrets file is its own: one of another cluster or another
flavor is refused. A material no image of its cluster declares any more is kept and marked orphaned,
until chalkctl secrets prune removes it. A material whose declared generation parameters changed,
such as a CA's subject, keeps its value; a rotation adopts the new parameters. A material whose
declared type changed is refused: declare it under a new name.

Every image of a cluster declares the same materials. The command reads them from each image's
directory, or from the contract of its OCI artifact, and names a cluster whose image is not built
yet. It changes the secrets file in place, keeping its previous version as <file>.prev, and writes
it only when something changed. config apply, upgrade and install refuse an image that declares a
material the file lacks and name this command.`

const secretsSyncExample = `  # After building the images, generate what they declare.
  chalkctl secrets sync

  # Sync the cluster db-a of cluster files of several clusters.
  chalkctl secrets sync -c db-a`

const secretsPruneLong = `Removes from the secrets file the materials marked orphaned, which no image of their cluster
declares any more, of the cluster -c/--cluster names, else of the context's, else of
the cluster files' only cluster. It reads what the cluster's images declare first: a material they
declare again keeps its value and loses the mark, and a cluster whose image is not built yet is
refused. It changes the secrets file in place, keeping its previous version as <file>.prev. Prune
once no node runs an image that declares the material.`

const secretsPruneExample = `  chalkctl secrets prune --cluster lab`

const nodeLong = `Manages one node: renews its node certificate, makes the image staged on it boot next, reboots it
held by its flavor, lists and runs the diagnostics its image declares, and writes the installed
state of a node of the container platform. Flavors add commands of their own.`

const nodeExample = `  chalkctl node renew w1
  chalkctl node activate w1
  chalkctl node reboot w1
  chalkctl node diag w1 route-get address=2001:db8::1
  chalkctl node state n1 --out state/n1`

const nodeDiagLong = `Lists the diagnostics a node's image declares, or runs one. A diagnostic is a read-only command of
the image, such as ip route get, that chalkd runs on the node in a sandbox of its own. Without a
diagnostic, the command lists each one's role and description, and below it each parameter: in
brackets when it may be left out. With one, it passes the parameters given as
<parameter>=<value>, which the node checks against their types, and prints what the command
prints on standard output and standard error. It fails when the command fails, runs longer than
its timeout or prints more than 1 MiB.

Every image declares addresses, links, routes, route-get, neighbours, ping, dns-query,
tcp-connect and nft-ruleset; flavors and extensions add more. Running a diagnostic needs the role
it lists. A node in maintenance mode is reached with --fingerprint or --insecure as well.`

const nodeDiagExample = `  # List w1's diagnostics.
  chalkctl node diag w1

  # The route w1 takes to an address.
  chalkctl node diag w1 route-get address=2001:db8::1

  # Whether w1 reaches a registry's port.
  chalkctl node diag w1 tcp-connect address=2001:db8::5000 port=443`

const nodeRenewLong = `Issues the node a new node certificate and key from its cluster's node issuer and delivers them,
also once the node's own certificate expired. Without a node, it renews every node of the cluster,
the one -c/--cluster or the context names or the cluster files' only one, whose certificate is
in its renewal window: two thirds into its lifetime. A run of config apply, upgrade or node reboot
renews those nodes too, unless the cluster's flavor holds the node issuer and renews them itself.
Such a node is verified by the cluster CA as of its certificate's start, so chalkctl trusts the
node's old key: someone holding a leaked, expired key of the node and sitting in its network path
could receive the new certificate in its place. That is inherent to recovering a node; renewing node
certificates before they expire avoids it.

A node whose certificate was issued before its name's cutoff, which chalkctl node revoke sets,
is refused, and so is every node of a cluster whose cluster files list a retired name.
--ignore-revoked renews a revoked node all the same: the cutoff moves past the new certificate in
the secrets file, so the node stays revoked, and the other nodes get the moved cutoff.`

const nodeRenewExample = `  chalkctl node renew w1

  # Renew the nodes of the cluster lab whose certificates are due.
  chalkctl node renew -c lab`

const nodeCertificateLong = `Shows the node certificate a node presents: its subject and issuer, the node issuer of its
cluster; when it starts, which every chalkos issuer backdates by an hour for clocks that lag; when
it was issued, an hour after its start; when it expires; and when it is due for renewal, two
thirds into its lifetime. An expired certificate is shown too.`

const nodeCertificateExample = `  chalkctl node certificate cp2
  chalkctl node certificate cp2 -o json`

const configLong = `Delivers a node's config from the cluster files and acts on its trial or pending config. config
apply delivers the config, and chalkctl apply is its short form. config confirm confirms a config
on trial, config rollback delivers a node's previous config again, and config discard drops the
config a node holds pending for its next upgrade.`

const configExample = `  # Deliver w1's config on trial for five minutes, or, with the short form:
  chalkctl config apply w1 --secrets lab.age --try 5m
  chalkctl apply w1 --secrets lab.age --try 5m

  # Undo w1's last config delivery.
  chalkctl config rollback w1 --secrets lab.age`

const clientLong = `Manages clients, which let a person operate the cluster without the secrets file.`

const clientExample = `  chalkctl client new --name alice --role operator --secrets lab.age`

const clientNewLong = `Issues a client: a new key with a certificate from the cluster CA for --name and --role, and the
cluster CA that nodes' certificates chain to. It goes to one of:

  a context (default)  the context --context names, else the context in effect when its cluster
                       is the command's, else the context named after the cluster. The client
                       file goes to clients/<context>.json beside the config file of contexts,
                       mode 0600; a new context also gets the command's cluster files and
                       cluster, and becomes the current one when it is the first. A client the
                       context holds is replaced in one step, without --overwrite, and gives
                       --name and --role their defaults, so chalkctl client new --context lab
                       reissues it. A context of another cluster is refused.
  --out FILE           a client file to hand over, which chalkctl context set --client imports.
  --certs-dir DIR      client.cert, client.key (mode 0600) and ca.crt in DIR, created 0700, as
                       containers' certs.d and skopeo's --dest-cert-dir read them.

The three are exclusive; --overwrite replaces an existing --out file or --certs-dir key. A client
names its cluster, whose CA issued it: a command on another cluster refuses it, and a node of
another cluster fails the TLS handshake, which chalkctl reports as a node that does not accept the
client file.

A client file works for %s; every other command needs the secrets file or neither file.

A reader may read nodes' information, disks, status and logs; an operator may also upgrade,
activate staged images and reboot nodes; an admin may call every method of chalkd but the node's
own renewal. See
https://chalkos.dev/how-it-works/node/security/#chalkd-checks-the-role-of-every-request.

A --ttl longer than the longest client lifetime the secrets file records raises that record, which
a cluster CA rotation's finish waits for; from a secrets file chalkctl can't write, as one from
standard input, such a --ttl is refused.

The certificate is valid for --ttl, by default 30 days for an admin, 90 days for an operator and
a year for a reader. Issue a new file from the secrets file when it expires; chalkctl warns in
the last third of its lifetime, naming the context and the command that reissues it. The command
needs no cluster files. A --ttl longer than a year and than every client's issued before is
recorded in the secrets file, so node prune-revoked keeps the name's cutoff until the file
expires. A secrets file from standard input can't record it: chalkctl warns, and a later prune
may drop the cutoff before the file expires; name a writable secrets file for such a --ttl.`

const clientNewExample = `  # The operator's own client, in the context named after the cluster.
  chalkctl client new --name alice --role operator --secrets lab.age

  # Reissue the client of the context lab, with its name and role.
  chalkctl client new --context lab

  # A reader's client file for a dashboard.
  chalkctl client new --name grafana --role reader --ttl 720h --out grafana.json --secrets lab.age

  # A short-lived admin certificate for pushing to the cluster registry with skopeo.
  chalkctl client new --name push --role admin --ttl 8h --certs-dir registry-certs`

const storageLong = `Manages the volumes of an installed node.`

const storageExample = `  chalkctl storage reset w1 data`

const resetVolumeLong = `Wipes one volume of a node and creates it again, empty, the way the node's config defines it. Its
data is lost. A volume the config encrypts is sealed to the TPM again and, unless the node's
fallback is none, gets the second keyslot back: the node's recovery key or its password. A volume
the config leaves unencrypted is created without encryption. The command needs the cluster files, which
defines the volume. A node whose fallback is its recovery key needs the secrets file, from which the
key is derived. The reset refuses a config that changes another volume too, which a delivery carries
out, and runs once no config is on trial. A client that goes away does not stop a reset that has
begun.`

// resetVolumeConfirms says when storage reset asks, for its Meta.
const resetVolumeConfirms = "asks for the node's name on the terminal before it wipes the volume"

const resetVolumeExample = `  # Recreate the data volume of w1.
  chalkctl storage reset w1 data --secrets lab.age`

const recoveryKeyLong = `Prints the recovery key of a node, which unlocks its encrypted volumes when the TPM does not:
for example after a change of the Secure Boot keys or state, which the TPM measures in PCR 7. It
is derived from the secrets file's recovery secret and the node's name, so no file stores it.`

const recoveryKeyExample = `  chalkctl recovery-key w1`

const installLong = `Installs a node that waits in maintenance mode: a machine that booted the installer, or a
node's image booted for the first time. The node serves a self-signed certificate in maintenance
mode, so chalkctl verifies it by the SHA-256 fingerprint the node prints on its console
(--fingerprint), or accepts any certificate with --insecure and prints the fingerprint it saw,
which can be checked against the console afterwards.

A node whose image carries a Bootstrap CA accepts in maintenance mode only clients that CA issued.
chalkctl offers the bootstrap clients of the Cluster's spec.bootstrapClients and of
--bootstrap-client, files that chalkbuild bootstrap-ca client writes, and last its admin
certificate; the node gets the first one its Bootstrap CA issued, and chalkctl says which.

chalkctl sends the node its config, checked against the schemas of the image it installs, a node
certificate with the node's name in the cluster files, the cluster CA and the secret of its volumes'
second keyslot. It sends no materials: the node gets them with the first config apply of its
cluster, which brings a cluster whose flavor declares a bootstrap up wave by wave. A node that runs its
image already installs in place. A node that runs the installer also gets the image --image names,
or the node's image in the cluster files, and writes it to the disk its SystemDisk names: a disk on
which blkid finds no signature, one holding an unfinished install of the node, or any disk with
--wipe-disk. Once the image's store is on the disk, the image's own checker checks the config with
its rules, validators and renderers; a config it refuses leaves a disk that boots nothing, and the
next install of the image continues there. The node then reboots into the image. See
https://chalkos.dev/how-it-works/node/overview/#an-install-turns-a-machine-in-maintenance-mode-into-a-node.

A retired name is refused: it is never issued again. A name with a cutoff, which chalkctl node
revoke sets, installs: the new certificate is issued after the cutoff, so the reinstalled node is
let in. --ignore-revoked keeps it revoked instead: the cutoff moves past the new certificate, and
the other nodes get the moved cutoff. chalkctl warns of each image reference in the config that
names a tag but no digest.`

// installConfirms says when install asks, for its Meta.
const installConfirms = "asks for the node's name on the terminal before the installer replaces what the target disk holds with --wipe-disk"

const installExample = `  # Install cp1, comparing the certificate with the fingerprint on its console.
  chalkctl install cp1 --secrets lab.age \
    --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

  # Install w1 at an address of the network it booted into, with an image chalkbuild signed.
  chalkctl install w1 --secrets lab.age --address 192.168.1.50 --insecure \
    --image ./worker-image

  # Install w2, whose image carries a Bootstrap CA the Cluster names no client of.
  chalkctl install w2 --secrets lab.age --insecure --bootstrap-client prod-installer.pem`

const disksLong = `Lists a node's disks with their use, the partitions on them, and the properties a storage definition
selects disks by: size, type, model, serial number and WWN. A node in maintenance mode is reached
with --fingerprint or --insecure as well.

The command needs a reader client file or the secrets file. A node that the cluster files do not name
yet is reached at --address, in maintenance mode, and needs one only when its image or installer
was built with a Bootstrap CA; one built without accepts any client. A bootstrap client of that CA,
from the Cluster's spec.bootstrapClients or --bootstrap-client, does instead.`

const disksExample = `  # The disks of an installed node.
  chalkctl disks w1

  # The disks of a machine that booted the installer and is not in the cluster files yet.
  chalkctl disks --address 192.168.1.50 --insecure --secrets lab.age`

// applyShortLong opens the long description of chalkctl apply, which applyConfigLong continues.
const applyShortLong = `chalkctl apply is the short form of chalkctl config apply: it takes the same nodes and flags and
does the same.`

const applyConfigLong = `Delivers a node's config from the cluster files to the installed node. chalkctl checks it against the
contract of the image the node runs, and the node checks it again, replaces its config as a whole,
applies additive storage changes and restarts the units that read what changed. Several nodes get
it one after the other, and a node that runs it already is left alone, so the command run again
continues a run that stopped. A config that changes a version a flavor bounds across the cluster
runs ordered: the nodes that act for the others first, each on trial. See
https://chalkos.dev/operate/change-config/.

--diff prints what the config changes and checks nothing on the node; --dry-run has the node check
it as for a delivery, prints the plan and changes nothing. See
https://chalkos.dev/operate/change-config/#check-the-change-on-the-node.

--staged delivers to the image staged in the inactive slot alone, or without one holds the config
pending for the next upgrade. See
https://chalkos.dev/how-it-works/node/config/#a-node-keeps-one-config-slot-per-image.

--try applies the config on trial: unless chalkctl confirms it in time, the node rolls it back by
itself. See
https://chalkos.dev/how-it-works/node/config/#a-trial-rolls-a-config-back-unless-it-is-confirmed.`

// applyConfigDetails is the rest of config apply's description, which the reference page shows
// and --help leaves out.
const applyConfigDetails = `chalkctl checks the config with the image's change rules that read no facts. When the image's
rules refuse a change, the node refuses the whole config and names the remedy. chalkctl prints the
changes and the units it restarts, and warns of each image reference in the config that names a
tag but no digest, and delivers the config all the same. With cluster files, chalkctl refuses a
config that disagrees with another node of the cluster on a field that the image or the other
node's image marks as held alike by every node of a cluster; it does not compare a node whose
config cannot be read. When another node's image cannot be read, chalkctl compares the config with
that node only on the fields the config's own image marks, and warns of it. See
https://chalkos.dev/how-it-works/node/config/#change-rules-decide-which-changes-a-node-accepts.

With several nodes, config apply stops at the first that fails; a node named twice gets the config
once. --address gives each node's address as NODE=ADDR where it is not the cluster files'. chalkctl
checks every node's status and config before the first node gets anything. --staged, --diff and
--no-confirm take one node.

In an ordered run the flavor reads the versions every node runs and refuses a config that breaks
its bounds, such as a version skew policy. The nodes that act for the others, its coordinators,
go one at a time, each held by its flavor and on trial, for --try or
else 10 minutes, until its flavor finds it serving with the config; then the other nodes. The first
failure rolls that node's trial back at once, and chalkctl prints which nodes run which version.
--until deliver leaves the first node's trial open for config confirm. An ordered run goes without
--materials. See https://chalkos.dev/operate/change-config/.

--dry-run prints the diff, the config the node would run, the outputs that would change, the
effects with what fires each, the storage changes, and the staged or pending config the delivery
writes; a refusal exits 1. --dry-run takes several nodes, and without a node it checks every node
a delivery would take: each node of the cluster that is not locked. Its error names the nodes whose
config is refused apart from those it could not check, such as a node on trial or one whose
certificate its cutoff revokes, which gets no config, as with a delivery. It goes without
--diff, --try, --no-confirm, --ignore-unit and --materials. With --staged the plan
has no outputs or effects, which that image takes when it boots.

For config delivered to the running image, --ignore-readiness makes failed runtime readiness
checks warnings and lets their effects continue. It still runs the probes, validates the config,
requires prerequisite actions to succeed, and uses the usual trial health checks. A dry run says
that failed checks would be ignored, without running the probes.

Each image on a node keeps its own config, which it checks itself. A delivery to the running image
goes to the staged image too, which checks it before anything changes; once the running image
applied it, the node writes the staged image's config, except that of a rollback's image while its
boot is not found healthy. When that write fails, the command fails naming it, and running it
again writes it. With --staged nothing restarts. A config --staged holds pending is taken by the
next upgrade unless that carries config of its own. chalkctl checks it against the node's image
in the cluster files; the node only parses it, as no image is there to check it against. A pending
config carries no fallback secret. A delivery to the running image replaces a pending config too,
and config discard drops it.

--try takes a duration from 10s to 24h. chalkctl confirms over a new connection, once the node is
healthy and its flavor finds it serving with the config; --ignore-unit leaves a unit out of the
health check, one unit per flag, and chalkctl warns of units that failed before the trial. When
the config is not confirmed, or the answer to its delivery is lost, chalkctl waits up to two
minutes after the deadline for the node's rollback, reports it and exits non-zero. Interrupting
chalkctl leaves the trial open. A trial delivers config alone and is refused for a config that
changes the node's storage; while it is open, the node refuses other deliveries, upgrades and
image rollbacks. --no-confirm leaves the trial open for config confirm, and config rollback ends
it at once.

A node whose image declares managed materials gets them, cut from the secrets file for its role,
when it does not hold them yet or holds older ones: another cluster's, or another value of a
material other than its leaves. --materials delivers them, fresh leaves included, even when the
node holds them and its config is unchanged. A node whose certificate was issued before its
name's cutoff, which chalkctl node revoke sets, is refused unless --ignore-revoked, which delivers
to it but renews no node certificate of it, with a warning, and a cluster whose cluster files
list a retired name gets nothing. The cutoff covers the node certificate alone: a revoked node
that gets its materials with --ignore-revoked, as with --materials, gets fresh leaves, which the
cluster's own software accepts. The cluster's pending revocations run first.`

const applyConfigExample = `  # Apply w1's changed network and labels.
  chalkctl config apply w1 --secrets lab.age

  # Give w1 its materials again, with new leaf certificates.
  chalkctl config apply w1 --secrets lab.age --materials

  # Show what w1's config in the cluster files changes on the node, changing nothing.
  chalkctl config apply w1 --secrets lab.age --diff

  # Have w1 and w2 check their config, renderers included, and show what a delivery would do.
  chalkctl config apply w1 w2 --secrets lab.age --dry-run

  # Have every node of the cluster check its config, as before a delivery to all of them.
  chalkctl config apply --secrets lab.age --dry-run

  # Deliver w1's config for the image an upgrade staged, or without one hold it pending for w1's
  # next upgrade.
  chalkctl config apply w1 --secrets lab.age --staged

  # Drop the config w1 holds pending.
  chalkctl config discard w1 --secrets lab.age

  # Undo w1's last config delivery.
  chalkctl config rollback w1 --secrets lab.age

  # Try w1's changed network for five minutes; w1 rolls it back unless chalkctl reaches it again.
  chalkctl config apply w1 --secrets lab.age --try 5m

  # Keep a trial open while you test by hand, then keep the config.
  chalkctl config apply w1 --secrets lab.age --try 30m --no-confirm
  chalkctl config confirm w1 --secrets lab.age

  # Deliver the cluster's config to every node. When it changes what the flavor bounds, the
  # coordinators get it first, one at a time, each on trial until the flavor finds it serving.
  chalkctl config apply cp1 cp2 cp3 w1 w2 --secrets lab.age

  # Walk the coordinators by hand: deliver to the first that lacks the config, leave its trial
  # open, check it, confirm it, and run the first command again for the next.
  chalkctl config apply cp1 cp2 cp3 --secrets lab.age --until deliver
  chalkctl config confirm cp1 --secrets lab.age`

const confirmConfigLong = `Confirms the open trial of a node's config, as config apply --try does without --no-confirm, so
the node keeps the config. A trial stays open after config apply --try --no-confirm, after
config apply --until deliver, and when chalkctl was interrupted.

chalkctl first waits for the image's flavor to find the node serving with the config; when it
does not by the deadline, chalkctl rolls the config back at once. It then confirms over a
new connection once the node is healthy, trying until the trial's deadline while it is not, or for
two minutes past it after a failed rollback, which the node still lets a confirmation end. A
rollback that failed after it changed the node can no longer be confirmed: config rollback
finishes it.

When the cluster's run record holds the run that left the trial open, the command records the
node's delivery as done. Once it rolled the config back, it records the node pending again and a
run that succeeded as rolled back; a run stopped at --until deliver stays stopped.

The node keeps the config on trial, so the command needs no cluster files.`

const confirmConfigExample = `  # Keep a trial open while you test by hand, then keep the config.
  chalkctl config apply w1 --secrets lab.age --try 30m --no-confirm
  chalkctl config confirm w1 --secrets lab.age`

const rollbackConfigLong = `Delivers a node's previous config again: the config the running image ran before the last
delivery, which the node keeps. It goes through the same checks, storage changes and restarts as
any delivery, so the image's rules may refuse it, as when the config it replaces added a volume.
The config it replaces becomes the previous one, so a second rollback undoes the first. It restores
the config documents alone: the cluster CAs, the node certificate and the node's materials stay as
they are. An upgrade's image starts without a previous config. --diff
prints what the rollback changes and changes nothing.

During a trial, the rollback goes to the config from before the trial at once and ends the trial.
It also finishes a rollback at a trial's deadline that failed after it changed the node. After a
trial's rollback, the config on trial is the node's previous config, which the command delivers
again without a trial. When the cluster's run record holds the run that left the trial open, the
command records the node pending again and a run that succeeded as rolled back; a run stopped at
--until deliver stays stopped.

The node keeps the config it rolls back to, so the command needs no cluster files.`

const rollbackConfigExample = `  # Show what undoing w1's last config delivery changes, then undo it.
  chalkctl config rollback w1 --secrets lab.age --diff
  chalkctl config rollback w1 --secrets lab.age`

const discardPendingLong = `Drops the config a node holds pending for its next upgrade, which config apply --staged leaves on
a node without a staged image, and names the config it dropped. The node holds the config, so the
command needs no cluster files.`

const discardPendingExample = `  # Drop the config w1 holds pending.
  chalkctl config discard w1 --secrets lab.age`

const statusLong = `Shows an installed node's status. Its first line sums it up: healthy, or the problems the lines
below show, such as a boot not found healthy yet, a volume missing or a unit that failed. Then
come the config stored for the running image and whether it is the cluster files', a live activation,
a trial, a staged or pending config, the platform, the image the node booted and whether that boot
was found healthy, an upgrade staged, active or failed, the previous config and image a rollback
restores, whether the store is the cluster files' image, the module policy, the volumes, the outputs,
each flavor's section, the certificates, the CAs the node trusts, its clock and the failed units.
See https://chalkos.dev/operate/status-and-logs/.

Without a node, the command reads every node of the cluster at once, each within 15 seconds, and
prints a line of each: its image, whether its boot was found healthy, how its config compares with
the cluster files' or until when it is on trial, and how many problems it shows. A node that does not
answer is unreachable and stops none of the others.

-o json prints the same for programs: each node's name, whether it is healthy, its problems, how it
compares with the cluster files, and its answers to the node API's Info and Status and the
flavor's status in protojson. See
https://chalkos.dev/operate/status-and-logs/#gate-a-pipeline-on-chalkctl-status.

status decrypts no sops:// or age:// source of a Secret document, so it asks for no key. When the
config the cluster files give the node takes values from such sources, status does not know its
version: it says so in place of comparing it, and chalkctl config apply --diff <node> compares it.

--endpoints reads no node's status. It takes the Endpoint documents of the cluster's first node,
which every node holds alike, and checks each port of each of their addresses: a TCP connection,
then a TLS handshake within 5 seconds each. It dials the addresses, never an Endpoint's host, so
the check needs no DNS; the handshake names the host as its server name. The handshake verifies no certificate: the check is one of reachability,
not of identity, and a server that asks for a client certificate counts as speaking TLS. The
command fails when any check fails.`

const statusExample = `  chalkctl status cp1

  # A line of each node of the cluster.
  chalkctl status

  # Fail unless every node is healthy.
  chalkctl status -o json | jq -e '.nodes | all(.healthy)'

  # Check that every port of every endpoint of the cluster lab answers.
  chalkctl status -c lab --endpoints

  # On the cluster of the lab lab, whose context chalklab create registers.
  chalkctl status cp1 --context lab`

const logsLong = `Prints a node's journal of the current boot, of every unit or of --unit alone; with --follow it
keeps printing new entries until interrupted, starting with the last 100 entries. --lines starts
with that many of the last entries, or with the whole boot at 0. A node in maintenance mode is
reached with --fingerprint or --insecure as well.`

const logsExample = `  # Follow chalkd's log on cp1.
  chalkctl logs cp1 --unit chalkd.service --follow

  # The last 20 entries of the boot.
  chalkctl logs cp1 -n 20`

const nodeActivateLong = `Makes the image staged on a node boot next, as chalkctl upgrade --until stage leaves it:
the node renames the image's UKI to its boot entry's name with the tries the image asks for, so
boot counting falls back to the running image should its boots fail. chalkctl names the image the
cluster files give the node, or with --image the image upgrade --image staged, by its root hash, and
the node refuses when it has no image staged or another one. With --image the command needs no
cluster files. The node checks the UKI again, and not the config: the image's own checker passed
the config before the image was staged. Asked again, the command says that the image boots next
already. The image boots with the node's next reboot, which chalkctl node reboot runs.`

const nodeActivateExample = `  chalkctl upgrade w1 --until stage
  chalkctl node activate w1
  chalkctl node reboot w1

  # Activate the image upgrade --image staged.
  chalkctl upgrade w1 --image ./worker-image --until stage
  chalkctl node activate w1 --image ./worker-image`

const nodeHookLong = `Runs one hook of the flavor of a node's image, as the image's hooks.json names it, through the
node's HookService, and prints the call's journal lines and its answer: OK, RETRY with the delay
the hook asks for, or DENIED with its reason, then the facts the hook gave as JSON. Each --arg sets
an argument: a value that parses as JSON is that value, any other value is a string. The node
checks the arguments against the hook's schema and the role the hook declares. A write hook takes
a fence first, as every command that changes a node does. With --staged the hook runs from the
image staged in the node's inactive slot and takes a fence whatever its effect, as the node admits
a staged call fenced alone. The command exits 1 when the hook denies.`

const nodeHookExample = `  chalkctl node hook db-1 caught-up
  chalkctl node hook db-1 quorum --arg excluding=db-2
  chalkctl node hook db-1 plan --staged`

const nodeRebootLong = `Reboots a node as chalkctl upgrade does once the node's image is active: its flavor holds it
first, as a flavor keeps its cluster's quorum or moves the node's work away; then the node reboots
into the image it boots next, and chalkctl waits until that boot was found healthy and its flavor
releases it. A node that falls back
or stays unhealthy stops the command and stays held; the command run again waits for it and
releases it. See https://chalkos.dev/how-it-works/node/upgrades/#the-node-boots-the-new-image-on-trial.

--no-drain reboots the node without its flavor holding or releasing it, and still waits. A node in
maintenance mode, reached with --fingerprint or --insecure, reboots without more.`

// nodeRebootDetails is the rest of node reboot's description, which the reference page shows and
// --help leaves out.
const nodeRebootDetails = `The image the node boots next is one activated by chalkctl node activate, or else the one it ran.
The node checks the health of the new boot itself, also of a boot of an entry blessed before, which
the boot loader does not count. A node whose boot settled and stays unhealthy for a minute stops the
command: the boot settled once systemd finished starting it and the image's health timeout, 300
seconds by default, passed since. A check that fails once, such as a service answering late, does
not stop the command, and a healthy look starts the minute over. When the node's status gave no ID
of the boot before the reboot, chalkctl cannot tell the new boot from that one and waits for
--timeout instead. A boot not found healthy within --timeout stops the command too and leaves the
node held. Holding a node may go through the cluster's coordinators, which the cluster files name.`

const nodeRebootExample = `  # Hold w1, reboot it into the image it boots next and release it once it is healthy.
  chalkctl node reboot w1

  # Reboot w1 without its flavor holding it first.
  chalkctl node reboot w1 --no-drain`

const nodeStateLong = `Writes the STATE an install would leave on a node of the container platform into a directory,
without reaching the node: container nodes are never installed. A container that mounts the
directory at /state starts as the installed node.

The directory holds the node's key and a certificate from the secrets file's node issuer, the
cluster's CAs and trust, the fence of the cluster's last command, the storage section of the
node's SystemDisk, the node's config in the config slot of its image, and the installed marker.
The SystemDisk must set encryption mode none and fallback none. The node's materials follow with
its first config apply, as after an install.

The directory must not exist or be empty. Writing a node's state again gives the node a new
identity: remove the old directory and start a new container from the new one. See
https://chalkos.dev/operate/container/.`

const nodeStateExample = `  chalkctl node state n1 --out state/n1`

const rotateLong = `Rotates a cluster's CA, its node issuer, or a material or group of materials of a cluster from
the secrets file, in phases every node confirms in its status before the next one starts: accept,
switch, refresh and finish. A rotation runs every phase and stops only at the guards of its finish
or at a node that stops it. --resume continues a rotation that stopped. See
https://chalkos.dev/how-it-works/node/certificates/#a-rotation-replaces-a-ca-in-four-phases.

The target is <cluster>/ca, the cluster CA; or <cluster>/node-issuer, the node issuer; or
<cluster>/<name>, a material or a group of materials the cluster's images declare, such as lab/cas,
a group of CAs, or lab/tokenKey. On cluster files of one cluster, or with -c/--cluster or
a context's cluster, the name alone does. A material is generated anew from its declaration as the
images declare it now, so a rotation adopts a changed subject, lifetime or algorithm. A material no
flavor rotates itself is delivered to its holders in each phase, and its finish waits for nothing.

The finish waits for every guard that holds: a time, such as the one in which the old cluster CA's
client certificates expire, and the read hooks a flavor declares for it, such as one that answers
whether every pod holds a token of the new key. While each guard that holds may pass on its own
within --timeout, as a hook that answers RETRY, rotate waits for it; otherwise it prints one line
per guard and exits, and --resume finishes the rotation once they pass. --finish-now passes every
guard that allows it, from the begin or on a rotation the secrets file records, and names the
guards it passed. A guard that keeps data readable may refuse it, and holds until it passes.

The finish also waits for the outputs chalkctl run wrote from the rotated materials before every
node accepted the new value, which runs outputs lists: they were issued by or trust the old value
alone, which the finish stops trusting. rotate names them with the commands that refresh them once
the accept phase is applied and at the finish, and after the end names those that still trust the
old value besides the new one.

The cluster CA's rotation never waits before its finish. The old cluster CA cross-signs the new one, which
signs the node issuer anew with its key; from the refresh on, nodes serve the cross certificate
after their chain, so client files that trust the old cluster CA alone keep verifying them. The
finish waits until every client certificate of the old cluster CA has expired, the longest
certificate lifetime after the switch: rotate then says when, and --resume finishes once that
time has passed. The deadline covers the client lifetimes the secrets file records, which client
new refuses to exceed where it can't record a longer one. After a leak of the old CA's key,
--finish-now finishes at once and the nodes refuse the old CA's client certificates from then on.

Each cluster runs one rotation at a time: a rotation holds its cluster's run lock and locks the
secrets file only for each write, writing its part into the file as it is then. With --out or the
secrets from standard input it holds the secrets file's lock for its life.

Use a dedicated cluster secrets file. It records the phase reached and is updated in place, keeping
the version from before the rotation as <file>.prev. SOPS files use their existing keys and support
in-place updates only. For native JSON and age bundles, --out can name a new file, and the secrets
file then stays locked for the command's life, and --recipient can change the age recipients. With
--secrets - and --out, rotate reads the secrets from standard input and locks no file, so it cannot
tell when another rotation of the same cluster runs: run one at a time.

Nodes whose names are retired, and nodes whose certificates were issued before their names' cutoffs,
are skipped and named, also a revoked node that refuses the run's admin certificate because it
trusts only the cluster CA before a rotation's switch. A node whose name has a cutoff waits until
its certificate can be read.
--ignore-revoked rotates every node, revoked or not. Remove revoked nodes from the cluster files
first. The cluster's pending revocations run first.`

const rotateExample = `  # Rotate the CAs of the group cas of the cluster lab. A flavor that rotates them itself may hold
  # the finish at guards, as until every pod trusts the new CAs; --resume finishes once they pass.
  chalkctl rotate lab/cas --secrets lab.age
  chalkctl rotate lab/cas --secrets lab.age --resume

  # After a leak of a key of the group, rotate it in one go, past every guard that allows it.
  chalkctl rotate lab/cas --secrets lab.age --finish-now

  # Rotate the node issuer of the cluster lab. It runs in one go: every node of lab trusts the new
  # one, gets a certificate of it, and then trusts it alone.
  chalkctl rotate lab/node-issuer --secrets lab.age

  # Rotate the cluster CA of lab. It runs up to the finish, which waits until the old CA's client
  # certificates have expired; --resume finishes once they have.
  chalkctl rotate lab/ca --secrets lab.age
  chalkctl rotate lab/ca --secrets lab.age --resume

  # After a leak of the old cluster CA's key, finish at once.
  chalkctl rotate lab/ca --secrets lab.age --finish-now`

const runLong = `Runs an operation of a flavor: a command its images' descriptor names, as chalkctl <flavor>
<operation> does, in a form that never takes a flavor for one of chalkctl's own commands. The
flavors are those of the cluster files' images, else that of the node --address NODE=ADDR names.
chalkctl keeps each descriptor it reads under $XDG_CACHE_HOME/chalkos/descriptors, so the help
names the flavors of images in a registry without reading it. Each operation's help says what it
does, its flags and the credentials it needs.`

const runExample = `  # Run the operation rebalance of the acmedb flavor, which chalkctl acmedb rebalance runs too.
  chalkctl run acmedb rebalance --max-moves 10`

const runsLong = `Shows the record of a cluster's last run. Every upgrade, node reboot and config apply records its
run in runs/<cluster>.json beside the secrets file, with its trail in runs/<cluster>.trail.jsonl:
its inputs, its waves of nodes, where each node stands and the fencing token it took. --runs-dir or
$CHALKOSRUNSDIR name another directory; with a client file the records are in
$XDG_STATE_HOME/chalkos/runs. A run that failed, was stopped or was fenced out continues with
--resume, which keeps the inputs it recorded; a failed or stopped run's last line names the
command. An upgrade resumes without its nodes and --image, config apply and node reboot with the
same nodes.
Some runs do not resume. A delivery stopped at its --until leaves its trial for config confirm or
config rollback. A run that used a flag its record does not keep, such as --ignore-readiness, or
whose images or config changed since, refuses --resume. Run the command again without --resume to
plan afresh from what the nodes report.
Beside the run record, runs/<cluster>.outputs.json tracks the files chalkctl run wrote for
operations whose outputs derive from the cluster's materials; runs outputs lists them and runs
forget drops them.`

const runsExample = `  chalkctl runs describe --secrets lab.age
  chalkctl runs outputs --secrets lab.age`

const runsDescribeLong = `Prints the record of a cluster's last run: its ID, kind, executor and fence, where it stands, the
command that ran it, a line per node with its role, state and the step it is in, and the run's
trail, the lines it printed with their times. -o json prints both as stored, as {"record": …,
"trail": […]}. The cluster is the one -c/--cluster names, else the context's, else
the cluster files' only cluster.`

const runsDescribeExample = `  # The record of the cluster files' cluster, beside the secrets file.
  chalkctl runs describe --secrets lab.age

  # Another cluster's, from a run directory of its own.
  chalkctl runs describe --cluster prod --runs-dir ~/ops/runs`

const clusterLong = `Moves the management of one cluster between chalkctl and the chalkos controller without touching
a node. import hands the cluster to a controller in a Kubernetes namespace; export brings it back
as cluster files.`

const clusterExample = `  chalkctl cluster import -c edge --to kubernetes://admin@lab/chalkos
  chalkctl cluster export -c edge --from kubernetes://admin@lab/chalkos --out edge-files --recipient age1...`

const clusterImportLong = `Creates the objects of a cluster in the namespace --to names, from the cluster files: the Cluster,
paused, its MachinePools and the Machines of their own, its MachineConfigs, a Secret of the values
of each MachineConfig's Secret documents, and the Secret <cluster>-secrets with the secrets file at
its store version. Each config file that files names becomes a MachineConfig named
<cluster>-<path>, after the level's own configs; each MachineConfig of the cluster files that the
cluster names keeps its name. The values Secret of a MachineConfig is <machineconfig>-values. --to
is kubernetes://<context>/<namespace> of the kubeconfig that $KUBECONFIG names, else
~/.kube/config; kubernetes:///<namespace> uses its current context.

Import then waits until the controller has read every node and found each running the image and
config the objects give it, and unpauses the Cluster. On drift, or when a node is not read within
--timeout, it releases and deletes what it created and leaves the nodes as they were.

Import changes no file. It records the handover in the cluster's run record,
runs/<cluster>.json. From then on chalkctl refuses every command that runs the cluster from these
files unless it is given --take-over, and warns on commands that only read it.

--out <dir>, in place of --to, writes the objects as YAML and creates nothing: <dir>/<cluster>.yaml
holds the Cluster, paused, its pools, Machines and MachineConfigs, and <dir>/<cluster>-secrets.yaml,
readable by its owner alone, the Secrets, the secrets store with the cluster's CA keys among them,
in plaintext. It records no handover and waits for no controller.

Import refuses an image of a directory: push it with chalkbuild oci and chalkbuild push, and name
its oci reference in the files first. It also refuses an unfinished run, and a namespace that
already holds an object of a name it would create, a MachineConfig that a cluster imported earlier
shares among them.`

const clusterImportExample = `  # Hand the cluster edge to the controller in namespace chalkos of context admin@lab.
  chalkctl cluster import -c edge --to kubernetes://admin@lab/chalkos

  # The kubeconfig's current context, with a longer wait.
  chalkctl cluster import -c lab --to kubernetes:///chalkos --timeout 20m

  # Write the objects to the directory edge-objects instead, for review or a GitOps repository.
  chalkctl cluster import -c edge --out edge-objects`

const clusterExportLong = `Brings a cluster the chalkos controller runs back to chalkctl. Export pauses the Cluster in the
namespace --from names, waits until no run of it is active, and releases it: the controller stops
reading its nodes and drops its finalizers, so deleting the objects removes no node. --from takes
the same forms as --to of cluster import.

Export then writes a new directory, --out, which may also be an empty one:

  chalkos.yaml          the guard %CHALKOS 1; the Cluster, its MachinePools and the Machines of
                        their own, each image pinned to the digest the controller resolved; and
                        every MachineConfig the cluster names, with its documents. The Endpoint
                        objects become the MachineConfig <cluster>-endpoints, first in the
                        Cluster's configs
  values.age            the values of the Secret documents, which name them as age:// sources
  <cluster>.age         the secrets file, at the store version of the Secret that holds it
  runs/<cluster>.json   a run record with the handover and the fence of the controller's last
                        run, or the newer fence a node holds, as after a command with --take-over

--plaintext writes values.json and <cluster>.json unencrypted instead, and the Secret documents
name file:// sources. Before it renames the directory to --out, export checks that the files give
every node the config version its Machine says the controller wants.

The objects stay in the namespace, released, and export prints the kubectl command that deletes
them. To give the cluster back to the controller instead, remove the annotation
fleet.chalkos.dev/release from the Cluster and unpause it.

Export refuses a cluster with an unfinished run, which the controller can give up with the
annotation fleet.chalkos.dev/abandon-run; an Operation of the cluster that runs or waits to run;
and, for now, a cluster with Machines a Provision made.`

const clusterExportExample = `  # Bring the cluster edge back as files encrypted to your age key.
  chalkctl cluster export -c edge --from kubernetes://admin@lab/chalkos --out edge-files --recipient age1q...

  # Unencrypted, for files kept safe by other means.
  chalkctl cluster export -c edge --from kubernetes:///chalkos --out edge-files --plaintext`

const upgradeLong = `Installs a new image on the nodes named, or on every node of the cluster: first the nodes that act
for the others, the coordinators, one at a time, then the other nodes in batches
of --max-unavailable. Without --image each node gets the image its pool names; with
--image, the nodes named or else those running an image of its name get it. Each node stages the
image, activates it and reboots into it, held by its flavor until its boot was found healthy. A
node that falls back, or is not found healthy within --timeout, stops the run; the command run
again continues where it stopped. See https://chalkos.dev/how-it-works/node/upgrades/.

--until stage or --until activate stops each node after that step and holds no node. See
https://chalkos.dev/operate/upgrade/#upgrade-step-by-step.

--recover recovers the nodes named when their cluster cannot serve an ordinary upgrade, leaving
the flavors out. It may interrupt workloads or lose a cluster's quorum. See
https://chalkos.dev/operate/upgrade/#recover-a-node-whose-cluster-is-unavailable.

--rollback boots the image the nodes ran before their last upgrade again instead of installing one.
See https://chalkos.dev/how-it-works/node/upgrades/#a-rollback-boots-the-image-before-again.`

// upgradeDetails is the rest of upgrade's description, which the reference page shows and --help
// leaves out.
const upgradeDetails = `Each node goes through the steps the step-by-step path runs one at a time: the node stages the
image in its inactive slot once the image's own checker accepted its config, as upgrade --until
stage stops there; it activates the image, which then boots next, as chalkctl node activate does;
and it reboots into the image as chalkctl node reboot does. Its flavor holds it before the reboot
and release it once its boot was found healthy. A node that falls back to the image before stops the
run. A node not found healthy within --timeout stops it too and stays held; the command run again
waits for it and releases it, unless the node fell back meanwhile: like any node that fell back, it
then stays held until a run reboots it into a fixed image, or into the same image once more with
--retry-failed, finds that boot healthy and has its flavor release it. Staging or activating an
image does not release it, nor does a run with --recover, which leaves the flavors out.

Before any node gets its image, the image's flavor checks the versions it brings against what the
cluster runs and refuse an image that would break their bounds. An upgrade also refuses a config
that changes a version the flavors bound against the config a node runs: chalkctl config apply
delivers that change first, in the order the flavors need.

--recover skips cluster version checks, config rollout guards and flavor coordination: no flavor
role queries, holds or releases. It needs only the named nodes' chalkd
endpoints, processes them in --max-unavailable batches without coordinator ordering, and still
checks credentials, image integrity and config, and waits for the new boot to pass the node's
health checks. The node's protection of a fallback image while its running boot is unblessed still
applies. The flag is client-side and works with installed nodes that have no recovery option of
their own.

Each node gets its config with the image, checked against it before any node is held, and
chalkctl prints a line of what it changes and warns of each image reference in the config that
names a tag but no digest; --diff prints the whole diff and changes nothing. Delivering config needs
the admin role: with an operator client file, each node gives the image its pending config, else
carries its own config over. A new volume is enrolled with the recovery key, which only the secrets
file gives, or the password --password-file holds.

No node gets an image that declares a material the secrets file lacks. With a client file, chalkctl
decrypts the secrets file for this check alone when an image declares materials: the context's
secrets, else the Cluster's spec.secrets.file. Without one it warns that the check was skipped.

With --rollback the nodes' inactive slots still hold the image before with its config. Every node
named, or every node of the cluster, must roll back to the same image or run it already, or the
command refuses and asks for the nodes by name. The run holds and releases each node as an upgrade
does; it stages nothing, so it takes --until activate and reboot alone. Run again, it continues
with the same image, and an upgrade to the cluster files' image undoes it.

Run again, an upgrade continues where it stopped, and --retry-failed installs the image once more
on nodes that fell back from it. See
https://chalkos.dev/how-it-works/node/upgrades/.

A run that names no node takes every node of the cluster: the one -c/--cluster names, else the
context's, else the cluster files' only cluster. A context other than the one meant reaches another
cluster, so chalkctl prints the nodes of the run before it asks.`

// upgradeConfirms says when upgrade asks, for its Meta.
const upgradeConfirms = "asks on the terminal before a run that names no node changes the first node of the cluster, unless --diff or --until stage stops it before a change"

const upgradeExample = `  # Upgrade the cluster files' only cluster, each node to the image its pool names.
  chalkctl upgrade

  # Upgrade the cluster lab of cluster files of several clusters.
  chalkctl upgrade -c lab

  # Upgrade w1 and w2.
  chalkctl upgrade w1 w2

  # Recover a node whose cluster cannot serve the upgrade.
  chalkctl upgrade cp1 --recover

  # Upgrade the nodes running an image of its name, two at a time, with an image chalkbuild signed.
  chalkctl upgrade --image ./worker-image --max-unavailable 2

  # Upgrade w1 step by step: stage its image, make it boot next, reboot into it.
  chalkctl upgrade w1 --until stage
  chalkctl node activate w1
  chalkctl node reboot w1

  # Boot the image w1 and w2 ran before their last upgrade again.
  chalkctl upgrade w1 w2 --rollback`

const validateLong = `Checks the config of the nodes named, or of every node of the cluster, as each node would
check it on its image: the set the cluster files give the node, every document against the schemas
of the node's image in the cluster files, and the set's translation. The image's change rules that
read no facts and compare with no running value run too, and so do the validators a flavor's
chalkctl plugin links. A valid node is also refused when its config disagrees with another node of
the cluster on a field that either node's image marks as held alike by every node of a cluster; a
node whose config is invalid is compared with none. A node is compared with another node whose image
cannot be read only on the fields its own image marks, with a warning. See
https://chalkos.dev/how-it-works/node/config/#chalkctl-and-chalkd-both-check-the-config.

The command prints a line for each node whose config is valid, with the digest of an image in a
registry, names each node whose config is not, and warns of a node whose SystemDisk leaves STATE,
which holds its keys and secrets, unencrypted, and of each image reference that names a tag but no
digest, which nodes pull by whatever the tag points to when they pull. A flavor's chalkctl plugin
may warn of what the nodes' config together leaves open. It reaches no node.

validate reads an image in a registry through the Mirror and Registry documents of the node's
config, as the node pulls it. For a host whose Registry sets ca: cluster or clientCertificate:
cluster, it reads with the cluster CA and certificate of the client file of the context in effect, or of
the one context of the cluster files and cluster, when there is one. It authenticates with the workstation's credentials, the
Docker config and that client file, and not with the passwords of the Registry documents' Secrets,
so a validate that reads an image does not show that a node's Registry password works. It reads
each image reference once per command: nodes that name the same reference through different
mirrors share the first read.

validate reads the file:// sources of Secret documents and decrypts no sops:// or age:// source,
so it asks for no key. It checks each key of such a source with a placeholder value, which no
rule or validator sees, as they see a Secret's values as hashes alone. It warns of each such key
and prints no config version, which hashes the values: whether the source decrypts and holds the
value shows when a command that delivers the config reads it.

A config validate passes can still be refused on delivery: validate runs no rule that reads the
node's facts or its running config, none of the image's other validators, and none of its
renderers or their checks. chalkctl config apply --dry-run has the node run all of them, and
changes nothing.

-o json prints the result as an object: nodes holds each node's node, valid, error when it is not,
the image it was checked against as image, imageReference, imageName, platform and rootHash, its
configVersion and its warnings; warnings holds the flavors' warnings and those of the nodes compared
with a node whose image cannot be read. It exits as the lines do.`

const validateExample = `  # Check every node of chalkos.yaml.
  chalkctl validate

  # Check two nodes of other cluster files.
  chalkctl validate cp1 w1 --file lab/chalkos.yaml`

const securebootLong = `Creates the Secure Boot keys of the machines an operator owns and enrols them in the firmware of a
node in maintenance mode whose firmware is in Setup Mode, without the firmware's setup screen. The
private keys stay on the workstation: chalkctl signs the updates of the firmware's variables, and
the node writes them. See https://chalkos.dev/operate/secure-boot/.`

const securebootExample = `  chalkctl secureboot new keys
  chalkctl secureboot enroll --keys keys --address 192.168.1.50 --insecure --secrets lab.age`

const securebootNewLong = `Creates a directory of Secure Boot keys: the platform key PK, the key exchange key KEK and the
db key, which signs images. Each is an RSA 2048 key in <name>.key, readable by its owner alone, and
a self-signed certificate in <name>.crt, valid for 20 years; firmware does not check the validity.
owner.txt holds a random GUID, the owner of the entries chalkctl secureboot enroll writes. The
directory must not exist or be empty.

chalkbuild sign signs images with db.key and db.crt. Whoever holds PK.key or KEK.key can change
which images the firmware starts, so keep the directory offline and backed up.`

const securebootNewExample = `  chalkctl secureboot new keys
  chalkbuild sign --key keys/db.key --cert keys/db.crt images/node-metal images/node-metal-signed`

const securebootEnrollLong = `Enrols the Secure Boot keys of --keys in the firmware of a node in maintenance mode, which must be
in Setup Mode, as firmware is once its platform key is cleared in its setup. chalkctl signs the
updates of db, KEK and PK, which ends Setup Mode, and the node writes them, then reboots; chalkctl
waits until it answers with Secure Boot on. The node refuses keys that would not start the boot
loader and UKI it booted, so sign the installer or image with the db key first (chalkbuild sign)
and boot it. See https://chalkos.dev/operate/secure-boot/#enrol-the-keys-in-setup-mode.

Option ROMs, the firmware of graphics, network and disk controller cards, need db to allow them:
--microsoft adds Microsoft's CAs, --option-roms the digests of the option ROMs the node loaded, and
--db-hash a digest of your own. The node refuses keys under which db would not allow every option
ROM it loaded; --skip-checks enrols them all the same. See
https://chalkos.dev/operate/secure-boot/#allow-the-cards-option-roms.`

// securebootEnrollDetails is the rest of secureboot enroll's description, which the reference
// page shows and --help leaves out.
const securebootEnrollDetails = `db and KEK are appended to what the firmware holds. chalkctl reads PK.key, PK.crt, KEK.key,
KEK.crt, db.crt and owner.txt from --keys; db.key, which signs images, may stay on the machine
that signs them. With --microsoft, db also gets Microsoft's UEFI CAs of 2011 and 2023 and its option
ROM CA of 2023, and KEK Microsoft's KEK CAs of 2011 and 2023; firmware needs them to start the
option ROMs of many graphics and network cards and boot loaders Microsoft signed.

The machine's firmware loads option ROMs at every boot. Under Secure Boot, db must allow each of
them, by a CA that signed it or by its digest. --option-roms asks the node for the SHA-256 digests
of the option ROMs its firmware loaded, as the TPM event log lists them, prints them and adds them
to db. --db-hash adds a digest of your own, such as that of an option ROM the machine did not load
this boot.

The node refuses the keys unless the boot loader and UKI it booted verify against db with the new
keys. It also refuses keys under which db would not allow every option ROM its TPM event log lists,
by its digest or by holding Microsoft's UEFI CA of 2011 or its option ROM CA of 2023, and option
ROMs dbx revokes. When the node cannot read its option ROMs, without a TPM for one, chalkctl says
so. --skip-checks skips both checks. A node that runs its image from its own disk deletes STATE,
which holds nothing before the install and which the TPM no longer unseals once the keys change,
and creates it again when it boots. The node writes PK last: when a write fails before it, the
firmware stays in Setup Mode and enroll can run again.

After the reboot the node makes a new certificate in maintenance mode, which chalkctl accepts
without verifying and prints the fingerprint of; compare it with the node's console before the
install. Like chalkctl disks, the command reaches the node by --address, with --fingerprint or
--insecure, and with a bootstrap client or its credentials when its image carries a Bootstrap CA.`

const securebootEnrollExample = `  # Enrol the keys in a machine that booted the signed installer, then install it.
  chalkctl secureboot enroll --keys keys --address 192.168.1.50 --insecure --secrets lab.age
  chalkctl install w1 --secrets lab.age --address 192.168.1.50 --fingerprint <fingerprint>

  # Enrol Microsoft's CAs too, for a graphics card's option ROM.
  chalkctl secureboot enroll --keys keys --microsoft --address 192.168.1.50 \
    --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

  # Enrol the digests of the option ROMs the machine loaded instead of Microsoft's CAs.
  chalkctl secureboot enroll --keys keys --option-roms --address 192.168.1.50 \
    --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08`

const nodeRevokeLong = `Revokes the certificates of a name issued until now on every node of the
cluster: the secrets file's revocation list gets a cutoff for the name, and chalkd refuses node and
client certificates of the name issued before it, on new connections and on those already open. A
certificate issued later is valid again, so a node reinstalled under its name works. --retire puts
the name on the retired list instead: no certificate is ever issued for it again, and the cluster's
own software may refuse it too.

The command runs on the cluster -c/--cluster names, else the context's, else the
cluster files' only cluster, and refuses a secrets file that holds other clusters too, whose nodes
would keep the old lists. It takes the cluster's run lock, waiting while another command holds it,
refuses a secrets file older than the trust the nodes hold, writes the lists, raises the trust
generation and pushes the new lists to every node that answers. A node that does not answer gets
them with its next delivery. The revoke phase of the flavor's descriptor runs when the cluster's
cluster files list the name; when it fails, the secrets file records it as pending, and the
cluster's next command, rotate and node prune-revoked run it again first. A name no cluster file
lists, as an old client certificate's, is revoked all the same.`

const nodeRevokeExample = `  # Revoke cp2's certificates before its disk is replaced and the node reinstalled.
  chalkctl node revoke cp2 --reason "disk replaced; reinstalling"

  # Retire w7, which left for good; then remove it from the cluster files.
  chalkctl node revoke w7 --retire`

const nodeRemoveLong = `Removes a node from its cluster: runs the actions of the remove phase of the
cluster's flavor about the node, such as moving its work away and leaving the cluster's
membership, and then retires its name on every node of the cluster, as chalkctl node revoke --retire
does. A remove phase that fails retires nothing; run the command again. Then delete it from its
MachinePool, or delete its Machine document.

--keep-name keeps the name, for a node reinstalled under it: revoke the name with chalkctl node
revoke before the install, and the next chalkctl config apply brings the node back.`

const nodeRemoveExample = `  # Remove w7, which leaves for good; then delete it from its pool.
  chalkctl node remove w7

  # Remove cp3 before its reinstall under the same name.
  chalkctl node remove cp3 --keep-name
  chalkctl node revoke cp3 --reason "reinstalling"`

const nodeUnrevokeLong = `Drops a name's cutoff from the revocation list and pushes the list to
every node of the cluster. A retired name stays retired: a replacement node needs a new name.`

const nodeUnrevokeExample = `  chalkctl node unrevoke cp2`

const pruneRevocationsLong = `Drops the cutoffs that lie further in the past than the longest a
certificate lives, a node certificate's year or the longest client lifetime chalkctl client new
issued, which refuse only expired certificates, and pushes the list to every node of the cluster.
Retired names are never dropped. While a cluster has pending revocations, which run first, nothing
is dropped.`

const pruneRevocationsExample = `  chalkctl node prune-revoked`

const runsOutputsLong = `Lists the outputs chalkctl tracks: the files chalkctl run wrote for flavor operations whose outputs
derive from the cluster's materials, as kubeconfigs issued from a CA. Each run of such an operation
that writes a file is recorded in runs/<cluster>.outputs.json beside the run record, with its
arguments and the versions of the materials it read; outputs written to standard output are not.
STATE says whether an output is current, expired, or stale: a rotation changed a material it
derives from, so it was issued by or trusts the old value. chalkctl rotate waits at its finish for
the stale outputs and prints the commands that refresh them. An entry whose files are gone is
dropped. The secrets file says which versions are current, as they follow the rotation it records.`

const runsOutputsExample = `  chalkctl runs outputs --cluster lab --secrets secrets.age

  # The record as stored.
  chalkctl runs outputs --cluster lab --secrets secrets.age -o json`

const runsForgetLong = `Stops tracking the outputs chalkctl run wrote to the files named: their entries leave the cluster's
outputs record, and no rotation waits for them any more. A file no entry names is an error.`

const runsForgetExample = `  chalkctl runs forget --cluster lab /home/op/lab/ci.kubeconfig`

const contextLong = `Manages contexts: named entries of $XDG_CONFIG_HOME/chalkos/config.yaml (default
~/.config/chalkos/config.yaml), each naming the cluster files, the cluster, and the client file or
secrets file a command uses. A context names no nodes or addresses: the cluster files hold them.

The context in effect is the one --context names, else the one $CHALKOSCONTEXT names, else the
current one, which chalkctl context use sets. chalkos.yaml in the current directory beats the
current context when it is other cluster files than the context's; --context and $CHALKOSCONTEXT
beat both. A command fills the flags it was not given from the context in effect: --file, then
-c/--cluster unless --file is given, then the credentials.

The file holds names and paths, never key material, and is written with mode 0600. Client files
copied into a context are kept in clients/ beside it, with mode 0600.`

const contextExample = `  # Keep a cluster's secrets file in a context, and switch to it.
  chalkctl context set site --file ~/site --cluster site --secrets ~/site/site.age
  chalkctl context use site

  # Use a client file an admin handed over.
  chalkctl context set lab --file ~/homelab --client ~/Downloads/bob.json`

const contextListLong = `Lists the contexts with their cluster, cluster files and credentials, and marks the context in
effect with *. A line on standard error says when $CHALKOSCONTEXT chose it, or when chalkos.yaml in
the current directory overrides the current context. -o json prints a list of objects with the
fields name, inEffect, file, cluster, client, clientPath, secrets, user, role, expires, clientCA
and problem.`

const contextListExample = `  chalkctl context list`

const contextUseLong = `Makes the context of the name the current one. Without a name, it lists the contexts and asks for
a number or a name on the terminal; without a terminal it fails. $CHALKOSCONTEXT, when set,
overrides the current context in that shell, and chalkos.yaml in the current directory does when
it is other cluster files than the context's: use warns of both.`

const contextUseExample = `  chalkctl context use lab

  # Pick one on the terminal.
  chalkctl context use`

const contextCurrentLong = `Prints the name of the context in effect, or ./chalkos.yaml when that file in the current
directory overrides the current context, or nothing when there is none. It exits 0 in each case
and reads one small file, so a shell prompt may call it every time.`

const contextCurrentExample = `  # ~/.bashrc or ~/.zshrc
  chalkos_ps1() { local c; c=$(chalkctl context current 2>/dev/null) && [ -n "$c" ] && printf '[%s] ' "$c"; }
  PS1='$(chalkos_ps1)'"$PS1"`

const contextShowLong = `Shows a context, by default the one in effect: its cluster files, cluster, client file with the
user, role, expiry and cluster CAs of its certificate, and secrets file; for a context with
neither credential, the secrets file its Cluster names. It never prints a key. -o json prints the
fields of chalkctl context list -o json, and secretsFrom, the Cluster that names the secrets file.
--ca prints the cluster CAs of the client file, PEM, as a Registry's ca and a cluster's readerCAs
take them; after a cluster CA rotation, print them again from a reissued client.`

const contextShowExample = `  chalkctl context show
  chalkctl context show lab -o json

  # The cluster CAs of the context edge, for another cluster's readerCAs.
  chalkctl context show edge --ca > edge-ca.pem`

const contextSetLong = `Creates the context of the name, or changes the fields its flags name; an empty value removes a
field. The first context created becomes the current one.

--client reads the client file, refuses one of another cluster than the context's, and copies it to
clients/<name>.json beside the config file with mode 0600, whatever the original's mode; the
original may be deleted then. Without a cluster, the context takes the client file's. An expired
client file is taken with a warning, so a context can be prepared before a new one arrives.
--secrets takes what --secrets of every command takes but -, as a later command can't read
standard input in its place; a path is made absolute. Cluster files that read must declare the
cluster.`

const contextSetExample = `  chalkctl context set site --file ~/site --cluster site --secrets ~/site/site.age
  chalkctl context set bob-lab --file ~/homelab --client ~/Downloads/bob.json

  # Remove the client file of a context.
  chalkctl context set lab --client ""`

const contextDeleteLong = `Deletes the contexts of the names and the client files chalkctl keeps for them in clients/. A client
file elsewhere, as one a lab keeps in its state directory, stays. Deleting the current context
leaves no context current.`

const contextDeleteExample = `  chalkctl context delete bob-lab`
