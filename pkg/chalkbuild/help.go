package chalkbuild

// The long descriptions and examples of chalkbuild's commands, which its help and the generated
// reference pages show.

const rootLong = `chalkbuild prepares the images Nix builds for a chalkos cluster's nodes, on the machine that
holds the Secure Boot db key. Nix builds images unsigned, so the key never enters the Nix store or
a binary cache. chalkbuild sign signs a copy of an image directory or of an OCI image layout, which
chalkbuild oci and an image's oci attribute write, and chalkbuild push pushes a signed layout to a
registry. The cluster files name a signed image directory, or the reference push prints.
chalkbuild bootstrap-ca creates a Bootstrap CA, which limits who installs the images, and issues
its installers' client certificates. chalkbuild never talks to nodes, and its commands need no
secrets file or client file.`

const rootExample = `  nix build .#node-metal -o images/node-metal
  chalkbuild sign --key db.key --cert db.crt images/node-metal images/node-metal-signed

  # Publish the image to a registry.
  nix build .#node-metal-oci -o oci/node-metal
  chalkbuild sign --key db.key --cert db.crt oci/node-metal oci/node-metal-signed
  chalkbuild push oci/node-metal-signed ghcr.io/example/node-metal:v1`

const ociLong = `Writes an image directory, as nix build makes it, as an OCI image layout: one manifest of the
artifact type application/vnd.chalkos.image.v1. Its config is the image's header: its ID, root
hash, architecture, platform, revision and tag. Its layers, uncompressed, are the store data the
root hash covers, the hash tree, the UKI, the boot loader and the contract, a tar of metadata.json,
schemas/, repart.d/ and facts/. Its annotations are those metadata.json names, such as the git
revision and tag. The same image directory always makes the same layout, and
an image's oci attribute runs this command. The layout directory must not exist; when anything
fails, or Ctrl-C stops the command, it is removed again. The command needs no secrets file or
client file.`

const ociExample = `  chalkbuild oci images/node-metal oci/node-metal`

const pushLong = `Pushes the chalkos image of an OCI image layout, as chalkbuild oci or chalkbuild sign writes
it, to a registry, and prints the reference of its manifest by digest,
<repository>@sha256:<digest>, which cluster files name as the image's oci source. The reference to
push to names its registry and a tag or a digest. chalkbuild authenticates with the credentials
docker login stores in docker's config, or with its credential helpers. It reaches a registry over
plain HTTP at localhost with a port, at a name ending in .localhost, at 127.0.0.1, at ::1, or at a
private (RFC 1918) address, and any other registry over HTTPS. Some registries, Quay among them,
reject a manifest of an artifact type they do not recognize unless an operator allow-lists it; the
registry's own documentation names the setting. The command needs no secrets file or client file.`

const pushExample = `  chalkbuild push oci/node-metal ghcr.io/example/node-metal:v1.5.0`

const signLong = `Copies an image directory, as nix build makes it, to a new directory and signs the copy with a
Secure Boot db key: the boot loader (/EFI/BOOT/BOOT*.EFI) and the UKIs (/EFI/Linux/*.efi) on the
ESP of its raw image and, in the installer's directory, of its ISO. No other file on the ESP gains
the signature. The raw image and the ISO are copied without their holes and the other entries
with symlinks resolved, so the copy holds no link into the Nix store and the input stays as it
is. chalkbuild then checks the UKI and the boot loader of each signed image against --cert, as
firmware with that certificate in db would. The output directory must not exist; when anything
fails, or Ctrl-C stops the command, it is removed again. The command needs no secrets file or
client file.

Given an OCI image layout, as chalkbuild oci writes it, it signs copies of the UKI and boot-loader
layers, checks them against --cert, and writes a new layout with them in place of the old layers
and a new manifest; the store, hash tree and contract layers are copied as they are. It prints the
new manifest's digest.`

const signExample = `  # Sign the build of the node-metal image into the directory the cluster files name.
  chalkbuild sign --key db.key --cert db.crt images/node-metal images/node-metal-signed

  # Sign the installer, raw image and ISO.
  chalkbuild sign --key db.key --cert db.crt installer installer-signed

  # Sign an OCI image layout.
  chalkbuild sign --key db.key --cert db.crt oci/node-metal oci/node-metal-signed`

const bootstrapCALong = `A Bootstrap CA limits who installs an image: a node that boots an image with one, through
mkImages's bootstrapCA, accepts in maintenance mode only clients whose certificate it issued. It
plays no part once the node is installed, so a cluster CA rotation leaves it, and the images, as
they are. The image builder keeps its key offline, encrypted with age, and issues a client
certificate to each cluster or team that installs the images. chalkctl presents the client the
node asks for, from the Cluster's spec.bootstrapClients or --bootstrap-client.`

const bootstrapCAExample = `  chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap --recipient age1qyqs...
  chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
    --name prod-installer --out prod-installer.pem`

const bootstrapCANewLong = `Creates a Bootstrap CA, a self-signed ECDSA P-256 CA valid for ten years that issues client
certificates alone. It writes two files to --out: bootstrap-ca.pem, the certificate alone, which
mkImages's bootstrapCA names, and bootstrap-ca.key.age, the key, encrypted to the --recipient
keys with age. It prints the certificate's SHA-256 fingerprint; chalkd prints its first eight
digits in maintenance mode. Neither file may exist: a CA is created once, and images carry its
certificate. To replace it, create a new one in another directory and build images with both
certificates in bootstrapCA until no machine waits on an old image.`

const bootstrapCANewExample = `  chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap --recipient age1qyqs...

  # Encrypt the key to two people, one with an SSH key.
  chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap \
    --recipient age1qyqs... --recipient "$(cat ~/.ssh/id_ed25519.pub)"`

const bootstrapCAClientLong = `Issues a client certificate of a Bootstrap CA for the installer of a cluster or team, and writes
it with its key to --out, a new file readable by its owner alone. chalkctl presents it to a node
in maintenance mode whose image carries the CA, when the Cluster's spec.bootstrapClients or
--bootstrap-client names the file; the chalkos controller reads it from a kubernetes.io/tls
Secret instead. The certificate is valid for a year unless --ttl says otherwise, and never beyond
the CA. A node in maintenance mode has no list of revoked certificates, so a client that leaks
installs machines until it expires; replace the CA then. --ca-key is decrypted with the --identity
files, or with chalkctl's default identities.`

const bootstrapCAClientExample = `  chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
    --name prod-installer --out prod-installer.pem

  # A client for one day of installs.
  chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
    --identity ~/.config/chalkos/age.key --name lab-installer --ttl 24h --out lab-installer.pem`
