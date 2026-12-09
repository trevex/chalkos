# Good commands

```sh
# A comment that names chalkctl bogus is no command.
chalkctl install cp1 --fingerprint 00ff --image ./image
chalkctl gen secrets --plaintext
KUBECONFIG=kubeconfig sudo chalkctl status cp1 --config=client.json | less
chalklab create --lab lab.yaml \
  --guest-forward 10.0.2.100:5000=127.0.0.1:5000
chalkctl logs cp1 --follow --unit chalkd.service > log.txt 2>&1
chalklab console cp1 --follow=false
chalkctl config apply --help
chalkctl upgrade --max-unavailable N # placeholders are not checked
chalkctl run acmedb rebalance --max-moves 10 # a flavor's operations are not checked
echo "$(chalkctl recovery-key w1)"
echo "key: $(chalkctl recovery-key w2 --file "$(pwd)")"
nix run .#chalkctl -- status cp1 --config client.json
nix run github:chalkos-dev/chalkos#chalklab -- create --lab lab.yaml
sudo -E chalkctl status cp2
sudo -u root chalkctl status cp3
env FOO=1 chalkctl status cp4
env -i PATH=/bin chalkctl status cp5
time chalkctl status cp6
chalkctl status cp7 --file $(pwd)
chalkctl logs cp1 > log.txt 2>&1 --unit chalkd.service
chalkctl logs cp1 &> log.txt --follow
chalkctl logs cp1 --follow -h
chalkctl install <node> --fingerprint <fp> --image <image.raw>
chalkctl status cp17 < input.txt 2> /dev/null
```

```console
$ chalklab status
chalkctl bogus is output here, not a command
$ chalkctl install cp1 \
> --fingerprint 00ff
```

```nix
{ chalkctl = "bogus"; }
```

!!! note

    ```bash
    chalkctl completion bash
    ```

```SH
chalkctl node reboot w1
```

```sh
$ chalkctl status cp8
nix develop -c chalkctl status cp9
nix develop .#ci --command chalklab status
timeout 60 chalkctl status cp10
timeout -s KILL --kill-after=10s 5m chalkctl status cp11
watch -n 5 chalkctl status cp12
watch 'chalkctl status cp13 | head'
exec chalkctl status cp14
sudo --user root chalkctl status cp15
echo "key: `chalkctl recovery-key w3`"
```

``` title="status.sh"
chalkctl status cp16
chalkcfg get Rack rack -o json
```

```{ .yaml title="values.yaml" }
chalkctl bogus
```
