# A page with snippets

A node's file, which its schema accepts:

```yaml title="nodes/w1.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w1}
spec:
  hostname: node-metal
```

- A block in a list, indented, with a misspelled field:

    ```yaml
    apiVersion: chalkos.dev/v1alpha1
    kind: Node
    metadata: {name: w2}
    spec:
      hostnme: node-metal
    ```

A kind no image declares, and an object of another API, which is not checked:

```yaml
apiVersion: storage.chalkos.dev/v1alpha1
kind: Manifest
metadata: {name: extra}
spec: {}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {replicas: 2}
```

A fragment, which is not checked:

```yaml
spec:
  hostnme: node-metal
```

An extension's kind, whose schema refuses the field:

```yaml
apiVersion: rack.example.org/v1alpha1
kind: Rack
metadata: {name: rack}
spec: {position: u12}
```

A block that is not YAML:

```yaml
key: [unclosed
```

A whole file and a fragment of one:

```nix title="flake.nix"
{
  outputs = _: { };
}
```

```nix
chalkos.kernel.moduleGroups = [ "gpu" ];
```

A list, which is not a config document:

```yaml
- one
- two
```

Two documents, the second with a misspelled field, and a syntax error on a block's second line:

```yaml
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w4}
spec: {hostname: node-metal}
---
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w5}
spec: {hostnme: node-metal}
```

```yaml
key: value
other: a: b
```

A block that only includes a section of a file, which the image build evaluates:

```nix
--8<-- "examples/bgp-extension/extensions/bgp.nix:kind"
```

YAML blocks that only include files, whose documents the homelab's check validates:

```yaml title="nodes/cp1.yaml"
--8<-- "examples/homelab/nodes/cp1.yaml"
```

```yaml
--8<-- "examples/homelab/chalkos.yaml"

--8<-- "examples/homelab/cluster/bgp.yaml"
```

A document that takes its spec from a section of a file, and one whose section holds a misspelled
field:

```yaml
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w6}
spec:
  --8<-- "testdata/snippets/sections.yaml:good"
---
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w7}
spec:
  --8<-- "testdata/snippets/sections.yaml:bad"
```

A document that takes several lines from a section, followed by a refused document and one that
is not YAML:

```yaml
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w8}
spec:
  --8<-- "testdata/snippets/sections.yaml:multi"
---
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w9}
spec: {hostnme: node-metal}
```

```yaml
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w10}
spec:
  --8<-- "testdata/snippets/sections.yaml:multi"
---
a: [
```

A cluster file that starts with the guard, followed by a refused document:

```yaml title="chalkos.yaml"
%CHALKOS 1
---
apiVersion: chalkos.dev/v1alpha1
kind: Node
metadata: {name: w11}
spec: {hostnme: node-metal}
```
