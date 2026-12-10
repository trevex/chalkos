package chalklab

// The long descriptions and examples of chalklab's commands, which its help and the generated
// reference pages show.

const rootLong = `chalklab runs the nodes of chalkos clusters as QEMU virtual machines on this machine, each with
Secure Boot and a TPM. A lab file (chalklab.yaml) names the cluster files and the nodes the lab
runs, of one cluster or of several, each with the MAC address of its NIC on a private network between the VMs. Each node's
chalkd, and each further port the lab file names, is forwarded to a port on 127.0.0.1. A
supervisor process keeps the VMs running in the background.

A lab's state (its disks, keys, the images it pulled, console logs, client files and the
cluster files that reach the nodes at their forwarded ports) lives in
$XDG_STATE_HOME/chalklab/<name>, by default ~/.local/state/chalklab/<name>, after the lab file's
metadata.name; two labs on one machine need two names, and --name chooses among them.

chalklab needs /dev/kvm, which most distributions grant to the kvm group. It never builds images.
Only create reads the clusters' secrets files, which their Cluster documents name; the other
commands work on the lab's state alone.`

const rootExample = `  # In a directory with a lab file and the cluster files it names.
  chalklab create
  chalklab status
  chalklab destroy`

const createLong = `Creates the lab of a lab file and brings the cluster up. chalklab reads the lab file
(chalklab.yaml, or --lab) and the cluster files it names; each node the lab file names runs the
kvm image its pool names, from an image directory or from a registry. An image from a
registry is pulled by the digest its tag resolves to when create starts, once per image, into
images/sha256-<hex> in the lab's state directory; the lab's cluster files name the image by
that digest. chalklab resolves and pulls the image on this machine as chalkbuild pull does, and
never through the Mirror and Registry documents of the node's config, which tell the nodes how
to pull: with the credentials of the Docker config, over plain HTTP to a registry at a loopback
or private address such as localhost:5000, verified by the CA certificates of --ca, and
presenting the certificate of the client file --client-file names when the registry asks for one.
chalkctl install, which chalklab runs, and the nodes read the image through those documents,
so a registry that serves plain HTTP still needs a Registry document of its host with
insecure: true for them. chalklab creates the
lab's Secure Boot keys and enrolls them in the VMs' firmware, copies each node's image and signs
the copy with them, gives each node a disk backed by it and the empty disks the lab file adds,
and starts the supervisor, which runs a TPM and a VM per node. Each VM's NIC on the lab network gets the MAC address the lab file gives it,
which the node's Network document must match; chalklab does not read the Network documents.
A node's memory, CPUs and disks default to 2048 MiB, 2 CPUs and one disk of 16G.

Each cluster of the lab's nodes must name its secrets file in its Cluster's spec.secrets.file,
relative to the cluster file, and the file must exist: chalklab passes it to every chalkctl
command on that cluster, with --cluster, so a lab of several clusters installs each node with
its own cluster's secrets.

chalklab first writes an admin client file per cluster. Each node boots its image in maintenance
mode; chalklab reads chalkd's certificate fingerprint from the console and installs the node in
place with chalkctl install --fingerprint. chalkctl reads the lab's cluster files, chalkos.yaml in
the lab's state directory: the lab file's cluster files with the lab's nodes at their forwarded
ports, and of their pools and clusters those that hold the lab's nodes.

The closing output exports the cluster files as $CHALKOSFILE, which chalkctl reads when a command
names no --file. A lab of one cluster keeps its client file in chalkctl.json and exports it as
$CHALKOSCONFIG, which chalkctl reads when a command names no --config or --secrets, so the
commands it prints name neither file. chalkctl reads one client file, so a lab of several
clusters keeps one per cluster, chalkctl-<cluster>.json, and the commands it prints name the
cluster and its client file with --cluster and --config.`

const createExample = `  # The lab file chalklab.yaml names the cluster files; each Cluster names its secrets file:
  #   spec:
  #     secrets: {file: {path: lab.json}}
  chalklab create

  # A lab of the clusters lab and net: run chalkctl on each with its client file.
  chalklab create --lab two-clusters.yaml
  export CHALKOSFILE=~/.local/state/chalklab/two/chalkos.yaml
  chalkctl status k1 --cluster lab --config ~/.local/state/chalklab/two/chalkctl-lab.json
  chalkctl status r1 --cluster net --config ~/.local/state/chalklab/two/chalkctl-net.json

  # Make a registry on the host's port 5000 reachable at 10.0.2.100:5000 in the VMs.
  chalklab create --guest-forward 10.0.2.100:5000=127.0.0.1:5000

  # Pull the images from a registry of a private CA that asks for a client certificate.
  chalklab create --ca cluster-ca.pem --client-file admin.json`

const statusLong = `Shows the lab's supervisor, each VM with whether it runs, the forwarded port of its chalkd,
the further ports its lab file forwards, as GUEST=HOST, and its console log, and the paths of the
lab's cluster files, client files and Secure Boot db key and certificate. The command needs no secrets file or client file.`

const statusExample = `  chalklab status`

const startLong = `Starts a lab again from its state, with its disks, firmware variables, TPM state and ports. When
the supervisor runs, it starts the VMs that stopped (for example a VM whose node powered off).
When no supervisor runs (for example after a reboot of this machine), chalklab starts the
supervisor, which starts every VM. Each node boots its disk as it is, so start pulls no image,
even when the tag of an image from a registry has moved since create: a node runs the image
create made its disk from, or the one chalkctl upgrade installed since. The command needs no
secrets file or client file.`

const startExample = `  chalklab start`

const consoleLong = `Prints a node's serial console log and follows what the node writes until interrupted;
--follow=false prints the log and exits. The console is read-only. The command needs no
secrets file or client file.`

const consoleExample = `  chalklab console c1

  # Print the log so far.
  chalklab console c2 --follow=false`

const signLong = `Signs the boot loader and UKIs of an image with the lab's Secure Boot db key, so the lab's VMs
boot it; an upgrade with an image built elsewhere needs that. An image in the Nix store cannot be
changed, so --out copies the image directory, with its schemas and metadata, into a new directory
and signs the copy, which chalkctl upgrade --image takes. An image in a registry is signed in the
directory chalkctl image pull writes. The command needs no secrets file or client file.`

const signExample = `  # Sign a copy of an image in the Nix store and upgrade the lab's nodes of its name with it,
  # with $CHALKOSFILE and $CHALKOSCONFIG exported as chalklab create prints them.
  chalklab sign images/node-kvm --out node-kvm-signed
  chalkctl upgrade --image node-kvm-signed

  # Sign an image from a registry in the directory it is pulled into.
  chalkctl image pull ghcr.io/example/node-kvm:v2 node-kvm-v2
  chalklab sign node-kvm-v2`

const destroyLong = `Stops the lab's supervisor, VMs, TPMs and network switch and removes its state: disks,
firmware variables, TPM state, keys, the images it pulled, console logs, cluster files and client
files. The state is kept when anything of the lab is still running. The command needs no
secrets file or client file.`

const destroyExample = `  chalklab destroy --name lab`
