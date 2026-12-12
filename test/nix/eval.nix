# Evaluation tests of chalkos.lib's image functions and the images they build; returns
# the tests in the form of lib.runTests, which the eval check runs.
{
  lib,
  pkgs,
  flakeLib,
}:
let
  inherit (flakeLib)
    mkImage
    mkImages
    mkInstaller
    nixosOf
    ociOf
    selectImages
    testsOf
    ;
  # An image of the outside flavor acmedb with the modules given, its flavor and hooks, and a
  # descriptor of them.
  acme =
    modules:
    (mkImage {
      name = "acme-metal";
      platform = "metal";
      inherit modules;
    }).nixos.config;
  acmeFlavor = {
    chalkos.flavor = "acmedb";
    chalkos.hooks = {
      quorum = flakeLib.hook { program = "/bin/acmedb-hooks"; };
      facts = flakeLib.hook {
        program = "/bin/acmedb-hooks";
        role = "reader";
      };
    };
  };
  acmeDescriptor =
    { config, ... }:
    let
      inherit (flakeLib) cel on;
      hooks = config.chalkos.hooks;
    in
    {
      chalkos.orchestration = {
        inherit (hooks) facts;
        roles.voter = cel "node.status.acmedb.member";
        order = [
          {
            select = cel "role.voter";
            maxParallel = 1;
          }
        ];
        health = {
          node = [ hooks.quorum ];
          settle = "2m";
        };
        phases.beforeReboot = {
          gates = [
            (hooks.quorum.on (on.anyOf (cel "role.voter && node.name != target.name")) {
              args = {
                excluding = cel "target.name";
                reboot = true;
                name = "x";
              };
            })
          ];
          timeout = "10m";
          onTimeout = "pause";
        };
      };
    };
  inherit (import ./lib.nix { inherit lib flakeLib; })
    fails
    refuses
    etcJSON
    hasPackage
    worker
    installer
    ;
  # The images most tests read, each evaluated once: the worker without modules on metal and kvm
  # with the installer.
  workerImages = mkImages {
    images =
      map
        (platform: {
          name = "worker-${platform}";
          inherit platform;
        })
        [
          "metal"
          "kvm"
        ];
  };
  w = workerImages.worker-metal.nixos.config;
  # A plain image that carries a third party's flavor, acmedb, with the NixOS modules given.
  acmedb =
    modules:
    (mkImage {
      name = "db-metal";
      platform = "metal";
      modules = [ { chalkos.flavor = "acmedb"; } ] ++ modules;
    }).nixos.config;
in
{
  # Every image carries its checker, chalkd, on its system path, where the chalkd of a node that
  # runs another image finds it as sw/bin/chalkd.
  testImageCarriesItsChecker = {
    expr = map (c: hasPackage "chalkd" c.environment.systemPackages) [
      w
      (acmedb [ ])
    ];
    expected = [
      true
      true
    ];
  };
  # mkImages builds each image of its list by its name, each the image directory with its name,
  # platform, flavor, OCI layout, SBOM, NixOS system and tests, a KVM image's containerDisk too,
  # and the installer.
  testMkImagesNames = {
    expr =
      let
        r = mkImages {
          images = [
            {
              name = "a";
              platform = "metal";
            }
            {
              name = "b";
              platform = "kvm";
              modules = [ { chalkos.flavor = "acmedb"; } ];
            }
          ];
        };
      in
      {
        names = lib.attrNames r;
        a = {
          inherit (r.a) name platform flavor;
        };
        b = r.b.flavor;
        build = lib.all lib.isDerivation [
          r.a
          r.b
          r.installer
        ];
        installer = lib.hasInfix "chalkos-installer" r.installer.name && !(r.installer ? platform);
        oci = lib.isDerivation r.a.oci && lib.hasSuffix "-oci" r.a.oci.name;
        nixos = r.b.nixos.config.chalkos.image.name;
        tests = r.a.tests.drvPath == r.a.nixos.config.system.build.chalkosTests.drvPath;
        sbom = lib.isDerivation r.a.sbom && lib.hasSuffix "-a.spdx.json.drv" r.a.sbom.drvPath;
        containerDisk = {
          a = r.a ? containerDisk;
          b = lib.isDerivation r.b.containerDisk && lib.hasSuffix "-b-container-disk" r.b.containerDisk.name;
        };
      };
    expected = {
      names = [
        "a"
        "b"
        "installer"
      ];
      a = {
        name = "a";
        platform = "metal";
        flavor = null;
      };
      b = "acmedb";
      build = true;
      installer = true;
      oci = true;
      nixos = "b";
      tests = true;
      sbom = true;
      containerDisk = {
        a = false;
        b = true;
      };
    };
  };
  # mkImages refuses two images of one name and an image named installer.
  testMkImagesRefusesDuplicateNames = {
    expr = {
      twice = fails (mkImages {
        images = [
          {
            name = "a";
            platform = "metal";
          }
          {
            name = "a";
            platform = "kvm";
          }
        ];
      });
      installer = fails (mkImages {
        images = [
          {
            name = "installer";
            platform = "metal";
          }
        ];
      });
    };
    expected = {
      twice = true;
      installer = true;
    };
  };
  # An image's name and platform are required names of lower-case letters, digits and dashes.
  testMkImageRefusesBadNames = {
    expr = {
      name =
        fails
          (mkImage {
            name = "A_b";
            platform = "metal";
          }).drvPath;
      platform =
        fails
          (mkImage {
            name = "a";
            platform = "x.y";
          }).drvPath;
      noName = fails (mkImage { platform = "metal"; }).drvPath;
      noPlatform = fails (mkImage { name = "a"; }).drvPath;
      entry = fails (mkImages {
        images = [
          {
            name = "Bad";
            platform = "metal";
          }
        ];
      });
    };
    expected = {
      name = true;
      platform = true;
      noName = true;
      noPlatform = true;
      entry = true;
    };
  };
  # selectImages keeps the images matching every field given, without the installer, and refuses
  # a field an image does not have; ociOf, nixosOf and testsOf map the images alone.
  testSelectImages = {
    expr =
      let
        r = mkImages {
          images = [
            {
              name = "a";
              platform = "metal";
            }
            {
              name = "b";
              platform = "kvm";
              modules = [ { chalkos.flavor = "acmedb"; } ];
            }
          ];
        };
      in
      {
        metal = lib.attrNames (selectImages { platform = "metal"; } r);
        acmedb = lib.attrNames (selectImages { flavor = "acmedb"; } r);
        both = lib.attrNames (
          selectImages {
            platform = "metal";
            flavor = "acmedb";
          } r
        );
        unknown = fails (selectImages { plattform = "metal"; } r);
        oci = lib.attrNames (ociOf r);
        nixos = lib.attrNames (nixosOf r);
        tests = lib.attrNames (testsOf r);
      };
    expected = {
      metal = [ "a" ];
      acmedb = [ "b" ];
      both = [ ];
      unknown = true;
      oci = [
        "a"
        "b"
      ];
      nixos = [
        "a"
        "b"
      ];
      tests = [
        "a"
        "b"
      ];
    };
  };
  # The image records its name.
  testImageNameRecorded = {
    expr =
      (mkImage {
        name = "node-metal";
        platform = "metal";
      }).nixos.config.chalkos.image.name;
    expected = "node-metal";
  };
  # Each image names itself and its platform, carries the flavor its modules set and the bootstrap
  # CA; the installer has no name, belongs to no platform and carries no flavor.
  testMkImagesDescribesEachImage = {
    expr =
      let
        i = mkImages {
          bootstrapCA = builtins.toFile "bootstrap-ca.pem" "PEM";
          images = [
            {
              name = "db-metal";
              platform = "metal";
              modules = [ { chalkos.flavor = "acmedb"; } ];
            }
            {
              name = "storage-metal";
              platform = "metal";
            }
          ];
        };
        summary = n: {
          name = n.config.chalkos.image.name;
          platform = n.config.chalkos.platform.name;
          inherit (n.config.chalkos) flavor;
          bootstrapCA = n.config.environment.etc ? "chalkos/bootstrap-ca.pem";
        };
      in
      lib.mapAttrs (_: i: summary i.nixos) i;
    expected = {
      installer = {
        name = null;
        platform = null;
        flavor = null;
        bootstrapCA = true;
      };
      db-metal = {
        name = "db-metal";
        platform = "metal";
        flavor = "acmedb";
        bootstrapCA = true;
      };
      storage-metal = {
        name = "storage-metal";
        platform = "metal";
        flavor = null;
        bootstrapCA = true;
      };
    };
  };
  # A flavor's module writes the flavor's name to /etc/chalkos/flavor, which chalkd reads; a plain
  # image and the installer have none.
  testFlavorFile = {
    expr =
      let
        file = c: c.environment.etc."chalkos/flavor".text or null;
      in
      {
        db = file (acmedb [ ]);
        plain = file w;
        installer = file (installer [ ]);
        option = (acmedb [ ]).chalkos.flavor;
      };
    expected = {
      db = "acmedb\n";
      plain = null;
      installer = null;
      option = "acmedb";
    };
  };
  # An image carries one flavor at most: one with modules that set two flavors fails on the
  # option's own merge; two modules that set one flavor are one flavor, and a null beside it is
  # no flavor. fails sees only that the evaluation throws, not that the merge's message is what
  # threw.
  testFlavorsExcludeEachOther = {
    expr = {
      both = fails (acmedb [ { chalkos.flavor = "otherdb"; } ]).chalkos.flavor;
      twice = (acmedb [ { chalkos.flavor = "acmedb"; } ]).chalkos.flavor;
      withNull = (acmedb [ { chalkos.flavor = null; } ]).chalkos.flavor;
    };
    expected = {
      both = true;
      twice = "acmedb";
      withNull = "acmedb";
    };
  };
  # An outside flavor's module sets the option as chalkos's own do.
  testOutsideFlavor = {
    expr =
      (mkImage {
        name = "acme-metal";
        platform = "metal";
        modules = [ { chalkos.flavor = "acmedb"; } ];
      }).nixos.config.environment.etc."chalkos/flavor".text;
    expected = "acmedb\n";
  };
  # Hooks and a descriptor need a flavor, and each hook is a program.
  testHooksNeedAFlavor = {
    expr =
      fails
        (acme [ { chalkos.hooks.x = flakeLib.hook { program = "/bin/x"; }; } ]).environment.etc;
    expected = true;
  };
  testOrchestrationNeedsAFlavor = {
    expr = fails (acme [ { chalkos.orchestration.roles.a = flakeLib.cel "true"; } ]).environment.etc;
    expected = true;
  };
  # A hook without a program fails: chalkd runs no hook of its own.
  testHookNeedsAProgram = {
    expr =
      fails
        (acme [
          acmeFlavor
          { chalkos.hooks.x.role = "reader"; }
        ]).environment.etc;
    expected = true;
  };
  # A program hook takes the node role: chalkd tells it which node calls.
  testHooksTakeTheNodeRole = {
    expr =
      fails
        (acme [
          acmeFlavor
          {
            chalkos.hooks.x = flakeLib.hook {
              program = "/bin/x";
              role = "node";
            };
          }
        ]).environment.etc."chalkos/hooks.json".source;
    expected = false;
  };
  # The certificates and trusts of services Status reports, as chalkd reads them.
  testStatusFiles = {
    expr =
      builtins.fromJSON
        (acme [
          {
            chalkos.certificates.server.file = "/var/lib/acme/server.crt";
            chalkos.trusts.ca.files = [ "/var/lib/acme/ca.crt" ];
          }
        ]).environment.etc."chalkos/status-files.json".text;
    expected = {
      certificates.server = {
        file = "/var/lib/acme/server.crt";
        optional = false;
      };
      trusts.ca.files = [ "/var/lib/acme/ca.crt" ];
    };
  };
  # renewVia names the Endpoint a node renews through, as chalkd reads it.
  testRenewVia = {
    expr =
      builtins.fromJSON
        (acme [
          {
            chalkos.nodeCertificate.renewVia.endpoint = flakeLib.cel "'issuers'";
          }
        ]).environment.etc."chalkos/node-certificate.json".text;
    expected = {
      renewVia = {
        endpoint = "'issuers'";
        port = "chalkd";
      };
    };
  };
  # The delivery check is a hook of chalkos.hooks.
  testDeliveryCheckIsAHook = {
    expr =
      fails
        (acme [
          acmeFlavor
          {
            chalkos.hooks.x = flakeLib.hook { program = "/bin/x"; };
            chalkos.nodeHooks.deliveryCheck = {
              name = "y";
              builtin = false;
              program = "/bin/y";
            };
          }
        ]).environment.etc."chalkos/hooks.json".source;
    expected = true;
  };
  # A step calls a hook through its attribute of chalkos.hooks, so a misspelt name is an
  # attribute error, which builtins.tryEval cannot catch: the test shows the attribute is missing.
  testMisspeltHookFails = {
    expr =
      let
        hooks = (acme [ acmeFlavor ]).chalkos.hooks;
      in
      {
        misspelt = hooks ? qorum;
        spelt = hooks ? quorum;
      };
    expected = {
      misspelt = false;
      spelt = true;
    };
  };
  # The descriptor's JSON: CEL as its expression, a Nix value as its CEL literal, a hook given
  # where a step goes as a step, and nothing for what is left unset.
  testDescriptorJSON = {
    expr =
      builtins.fromJSON
        (acme [
          acmeFlavor
          acmeDescriptor
        ]).system.build.chalkosOrchestrationSource;
    expected = {
      apiVersion = "orchestration.chalkos.dev/v1alpha1";
      flavor = "acmedb";
      facts.hook = "facts";
      roles.voter = "node.status.acmedb.member";
      order = [
        {
          select = "role.voter";
          maxParallel = 1;
        }
      ];
      health = {
        node = [ { hook = "quorum"; } ];
        settle = "2m";
      };
      phases.beforeReboot = {
        gates = [
          {
            hook = "quorum";
            on.anyOf = "role.voter && node.name != target.name";
            args = {
              excluding = "target.name";
              reboot = "true";
              name = ''"x"'';
            };
          }
        ];
        timeout = "10m";
        onTimeout = "pause";
      };
    };
  };
  # A simulation test needs the image's descriptor, and chalkos-rules runs only the config tests:
  # the image's own.
  testSimulationNeedsADescriptor =
    let
      test.chalkos.tests.upgrade = flakeLib.simulation { scenarios = ./fixtures; };
      jsonOf = c: c.system.build.chalkosTestsJSON.text;
    in
    {
      expr = {
        withoutDescriptor = fails (
          jsonOf (acme [
            acmeFlavor
            test
          ])
        );
        withDescriptor = fails (
          jsonOf (acme [
            acmeFlavor
            acmeDescriptor
            test
          ])
        );
        tests =
          lib.attrNames
            (builtins.fromJSON (
              builtins.unsafeDiscardStringContext (
                jsonOf (acme [
                  acmeFlavor
                  acmeDescriptor
                  test
                ])
              )
            )).tests;
      };
      expected = {
        withoutDescriptor = true;
        withDescriptor = false;
        tests = [
          "chrony-empty"
          "chrony-servers"
          "networkd-none"
          "networkd-static"
          "networkd-vlan"
        ];
      };
    };
  # A test has a config or a simulation, one of them.
  testTestTakesConfigOrSimulation =
    let
      config = ../../modules/node/examples/networkd/none.yaml;
      refused =
        test:
        fails
          (acme [
            acmeFlavor
            acmeDescriptor
            { chalkos.tests.t = test; }
          ]).system.build.chalkosTestsJSON.text;
      inherit (flakeLib.simulation { scenarios = ./fixtures; }) simulation;
    in
    {
      expr = {
        neither = refused { };
        both = refused { inherit config simulation; };
        config = refused { inherit config; };
        simulation = refused { inherit simulation; };
      };
      expected = {
        neither = true;
        both = true;
        config = false;
        simulation = false;
      };
    };
  # A node health hook is a hook alone or a step with arguments over the booting node. A step with
  # a place evaluates, and the check derivation refuses it: node health hooks take no on.
  testNodeHealthSteps = {
    expr =
      (builtins.fromJSON
        (acme [
          acmeFlavor
          (
            { config, ... }:
            let
              inherit (flakeLib) cel on;
              inherit (config.chalkos) hooks;
            in
            {
              chalkos.orchestration.health.node = [
                hooks.facts
                {
                  hook = "quorum";
                  args.excluding = cel "node.name";
                }
                (hooks.quorum.on (on.anyOf (cel "role.voter")) { })
              ];
            }
          )
        ]).system.build.chalkosOrchestrationSource
      ).health.node;
    expected = [
      { hook = "facts"; }
      {
        hook = "quorum";
        args.excluding = "node.name";
      }
      {
        hook = "quorum";
        on.anyOf = "role.voter";
      }
    ];
  };
  # A rotation's JSON: each and finishAfter as CEL, its steps as a phase's steps, a hook given
  # where a step goes as a step, and nothing for what is left unset.
  testRotationJSON = {
    expr =
      (builtins.fromJSON
        (acme [
          acmeFlavor
          (
            { config, ... }:
            let
              inherit (flakeLib) cel on;
              inherit (config.chalkos) hooks;
            in
            {
              chalkos.orchestration.rotations = {
                cas = {
                  each = cel "role.voter";
                  before = hooks.facts;
                  gate = hooks.facts.on on.target { };
                  hooks = [ (hooks.quorum.on on.target { args.excluding = cel "rotation.phase"; }) ];
                  refresh = hooks.quorum.on (on.anyOf (cel "role.voter")) { };
                  finishAfter = cel "duration('1h')";
                  finishGuards.drained =
                    hooks.facts.on (on.anyOf (cel "true")) { args.since = cel "string(rotation.switched)"; }
                    // {
                      expectWithin = "30m";
                      refreshOnRetry = true;
                      overridable = false;
                    };
                  finishGuards.current = hooks.facts.on (on.each (cel "true")) { };
                };
                tokenKey = { };
              };
            }
          )
        ]).system.build.chalkosOrchestrationSource
      ).rotations;
    expected = {
      cas = {
        each = "role.voter";
        before.hook = "facts";
        gate = {
          hook = "facts";
          on = "target";
        };
        hooks = [
          {
            hook = "quorum";
            on = "target";
            args.excluding = "rotation.phase";
          }
        ];
        refresh = {
          hook = "quorum";
          on.anyOf = "role.voter";
        };
        finishAfter = "duration('1h')";
        finishGuards = {
          drained = {
            hook = "facts";
            on.anyOf = "true";
            args.since = "string(rotation.switched)";
            expectWithin = "30m";
            refreshOnRetry = true;
            overridable = false;
          };
          current = {
            hook = "facts";
            on.each = "true";
          };
        };
      };
      tokenKey = { };
    };
  };
  # A rotation that still pauses fails the evaluation: pauseAfter, notes and finishGate are no
  # options.
  testRotationPausesAreGone = {
    expr =
      map
        (
          option:
          (builtins.tryEval (
            builtins.deepSeq
              (acme [
                acmeFlavor
                { chalkos.orchestration.rotations.cas.${option} = [ "refresh" ]; }
              ]).system.build.chalkosOrchestrationSource
              null
          )).success
        )
        [
          "pauseAfter"
          "notes"
          "finishGate"
        ];
    expected = [
      false
      false
      false
    ];
  };
  # bootstrap and join as JSON: CEL as its expression, the waves as order's, and nothing for what
  # is left unset.
  testBootstrapJoinJSON = {
    expr =
      let
        d =
          builtins.fromJSON
            (acme [
              acmeFlavor
              (
                { config, ... }:
                let
                  inherit (flakeLib) cel on;
                  inherit (config.chalkos) hooks;
                in
                {
                  chalkos.orchestration = {
                    bootstrap = {
                      select = cel "role.voter";
                      actions = [ (hooks.quorum.on on.target { }) ];
                      done = [ "BOOTSTRAPPED" ];
                      clusterId = cel "steps.quorum.facts.id";
                    };
                    join = {
                      order = [
                        {
                          select = cel "role.voter";
                          maxParallel = 1;
                        }
                      ];
                      joined = cel "node.status.acmedb.member";
                      timeout = "30m";
                    };
                  };
                }
              )
            ]).system.build.chalkosOrchestrationSource;
      in
      {
        inherit (d) bootstrap join;
      };
    expected = {
      bootstrap = {
        select = "role.voter";
        actions = [
          {
            hook = "quorum";
            on = "target";
          }
        ];
        done = [ "BOOTSTRAPPED" ];
        clusterId = "steps.quorum.facts.id";
      };
      join = {
        order = [
          {
            select = "role.voter";
            maxParallel = 1;
          }
        ];
        joined = "node.status.acmedb.member";
        timeout = "30m";
      };
    };
  };
  # A disruptive gate gives its reason; a duration is written as Go reads it.
  testDisruptiveShape = {
    expr =
      fails
        (acme [
          acmeFlavor
          (
            { config, ... }:
            {
              chalkos.orchestration.phases.beforeReboot.gates = [
                (config.chalkos.hooks.quorum.on flakeLib.on.target {
                  disruptive.when = flakeLib.cel "true";
                })
              ];
            }
          )
        ]).system.build.chalkosOrchestrationSource;
    expected = true;
  };
  testExpectDegradedShape = {
    expr =
      fails
        (acme [
          acmeFlavor
          {
            chalkos.orchestration.phases.beforeReboot.expectDegraded = {
              when = flakeLib.cel "true";
              for = "15 minutes";
            };
          }
        ]).system.build.chalkosOrchestrationSource;
    expected = true;
  };
  # An operation's arguments become a JSON Schema of the flags chalkctl gives it; its steps carry
  # CEL as their expressions and Nix values as CEL literals, and a render step its template's
  # text.
  # derivesFrom defaults to the materials the operation's issue steps issue from; a list given
  # replaces it.
  testOperationDerivesFrom = {
    expr = map (o: o.derivesFrom) [
      (flakeLib.operation {
        help = "h";
        steps = [
          (flakeLib.on.engine.issue {
            name = "a";
            from = "ca";
            subject.commonName = flakeLib.cel "'a'";
            validity = flakeLib.cel "'1h'";
          })
          (flakeLib.on.engine.issue {
            name = "b";
            from = "ca";
            subject.commonName = flakeLib.cel "'b'";
            validity = flakeLib.cel "'1h'";
          })
        ];
      })
      (flakeLib.operation {
        help = "h";
        derivesFrom = [ "proxyCA" ];
        steps = [ ];
      })
    ];
    expected = [
      [ "ca" ]
      [ "proxyCA" ]
    ];
  };

  testOperationJSON = {
    expr =
      (builtins.fromJSON
        (acme [
          acmeFlavor
          acmeDescriptor
          (
            { config, ... }:
            let
              inherit (flakeLib) cel on operation;
            in
            {
              chalkos.orchestration.commands.names = [
                "acmedb"
                "adb"
              ];
              chalkos.orchestration.operations = {
                credential = operation {
                  help = "Write a credential";
                  args = {
                    user = lib.mkOption {
                      type = lib.types.str;
                      default = "admin";
                    };
                    groups = lib.mkOption {
                      type = lib.types.listOf lib.types.str;
                      default = [ "ops" ];
                    };
                    validity = lib.mkOption {
                      type = flakeLib.types.duration;
                      default = "8h";
                      description = "How long the credential is valid.";
                    };
                  };
                  steps = [
                    (on.engine.issue {
                      name = "credential";
                      from = "ca";
                      subject = {
                        commonName = cel "args.user";
                        organizations = cel "args.groups";
                      };
                      validity = cel "args.validity";
                    })
                    (on.engine.render {
                      template = ./fixtures/operation/kubeconfig.tmpl;
                      values = {
                        endpoint = cel.endpointURL "config.documents.Cluster.spec.endpoint";
                        credential = cel "steps.credential";
                        cluster = "lab";
                      };
                      output = {
                        name = "kubeconfig";
                        type = "credential";
                        file = {
                          default = "kubeconfig";
                          mode = "0600";
                        };
                      };
                    })
                  ];
                };
                members = operation {
                  help = "List the members";
                  steps = [
                    (config.chalkos.hooks.quorum.on (on.anyOf (cel "role.voter")) {
                      args.excluding = "";
                      output = {
                        name = "members";
                        type = "table";
                      };
                    })
                  ];
                };
              };
            }
          )
        ]).system.build.chalkosOrchestrationSource
      ).operations
      // {
        inherit
          (builtins.fromJSON
            (acme [
              acmeFlavor
              { chalkos.orchestration.commands.names = [ "acmedb" ]; }
            ]).system.build.chalkosOrchestrationSource
          )
          commands
          ;
      };
    expected = {
      commands.names = [ "acmedb" ];
      credential = {
        help = "Write a credential";
        derivesFrom = [ "ca" ];
        args = {
          type = "object";
          properties = {
            user = {
              type = "string";
              default = "admin";
            };
            groups = {
              type = "array";
              items.type = "string";
              default = [ "ops" ];
            };
            validity = {
              type = "string";
              format = "duration";
              default = "8h";
              description = "How long the credential is valid.";
            };
          };
        };
        steps = [
          {
            name = "credential";
            engine = "issue";
            issue = {
              from = "ca";
              usages = [ "client" ];
              subject = {
                commonName = "args.user";
                organizations = "args.groups";
              };
              validity = "args.validity";
            };
          }
          {
            name = "render";
            engine = "render";
            render = {
              template = "server: {{.endpoint}}\ncertificate: {{.credential.cert}}\n";
              values = {
                endpoint = "endpoints[(config.documents.Cluster.spec.endpoint).endpointRef.name].urls[(config.documents.Cluster.spec.endpoint).endpointRef.port]";
                credential = "steps.credential";
                cluster = ''"lab"'';
              };
            };
            output = {
              name = "kubeconfig";
              type = "credential";
              file = {
                default = "kubeconfig";
                mode = "0600";
              };
            };
          }
        ];
      };
      members = {
        help = "List the members";
        steps = [
          {
            hook = "quorum";
            on.anyOf = "role.voter";
            args.excluding = ''""'';
            output = {
              name = "members";
              type = "table";
            };
          }
        ];
      };
    };
  };
  # An argument of a type chalkctl makes no flag of fails the evaluation.
  testOperationArgumentType = {
    expr =
      fails
        (flakeLib.operation {
          help = "x";
          args.x = lib.mkOption { type = lib.types.attrsOf lib.types.int; };
          steps = [ ];
        }).args;
    expected = true;
  };
  # The prerequisites serialized for live apply: links after networkd.
  testBuiltinEffectPrerequisites = {
    expr = lib.genAttrs [ "networkd" "links" ] (name: (etcJSON "effects.json" w).${name}.after or [ ]);
    expected = {
      networkd = [ ];
      links = [ "networkd" ];
    };
  };
  # An image of the base alone forwards only when its modules ask for it.
  testForwarding = {
    expr =
      let
        forwarding =
          c:
          lib.filterAttrs (
            k: _:
            lib.elem k [
              "net.ipv4.ip_forward"
              "net.ipv6.conf.all.forwarding"
            ]
          ) c.boot.kernel.sysctl;
        plainForwarding =
          (mkImage {
            name = "plain-metal";
            platform = "metal";
            modules = [ { chalkos.forwarding.enable = true; } ];
          }).nixos.config;
      in
      {
        plain = forwarding w;
        asked = forwarding plainForwarding;
      };
    expected = {
      plain = { };
      asked = {
        "net.ipv4.ip_forward" = 1;
        "net.ipv6.conf.all.forwarding" = 1;
      };
    };
  };
  # An image carries its platform's modules, those every image carries and its own; the installer
  # carries its own modules alone. In a list both define, the image's own entries come
  # first.
  testMkImagesAppliesModules = {
    expr =
      let
        mark = m: { boot.kernelParams = [ m ]; };
        i = mkImages {
          modules = [ (mark "every") ];
          images = [
            {
              name = "node-metal";
              platform = "metal";
              modules = [ (mark "image") ];
            }
          ];
          installer.modules = [ (mark "installer") ];
        };
        marks =
          n:
          lib.filter (
            p:
            lib.elem p [
              "every"
              "image"
              "installer"
            ]
          ) n.config.boot.kernelParams;
      in
      {
        node = marks i.node-metal.nixos;
        installer = marks i.installer.nixos;
        # chalkos's own metal module is among them: it sets the consoles.
        console = lib.any (
          d: lib.hasSuffix "modules/platforms/metal.nix" d.file
        ) i.node-metal.nixos.options.chalkos.consoles.definitionsWithLocations;
      };
    expected = {
      node = [
        "image"
        "every"
      ];
      installer = [ "installer" ];
      console = true;
    };
  };
  # mkImages and mkImage refuse arguments they do not have, as an image of mkImages's list does;
  # a platform other than metal and kvm is one of the image's modules alone.
  testMkImagesRefuses = {
    expr = {
      unknown = fails (mkImages {
        variants.node = { };
      });
      unknownEntry = fails (mkImages {
        images = [
          {
            name = "a";
            platform = "metal";
            flavor = "acmedb";
          }
        ];
      });
      unknownImage =
        fails
          (mkImage {
            name = "a";
            platform = "metal";
            platforms = [ "kvm" ];
          }).drvPath;
      custom =
        (mkImage {
          name = "node-esxi-8";
          platform = "esxi-8";
        }).nixos.config.chalkos.platform.name;
    };
    expected = {
      unknown = true;
      unknownEntry = true;
      unknownImage = true;
      custom = "esxi-8";
    };
  };
  # The container platform's image is a container: it keeps the shell checks of the system, sets
  # no kernel-wide sysctl, refuses one of the image's own and leaves chalkbuild's OCI layout out.
  testContainerPlatform =
    let
      image =
        modules:
        mkImage {
          name = "worker-container";
          platform = "container";
          inherit modules;
        };
      c = (image [ ]).nixos.config;
      set =
        cfg: lib.filter (k: cfg.boot.kernel.sysctl.${k} != null) (lib.attrNames cfg.boot.kernel.sysctl);
    in
    {
      expr = {
        isContainer = c.boot.isContainer;
        netOnly = lib.all (lib.hasPrefix "net.") (set c);
        global =
          refuses "set vm.swappiness on the host instead"
            (image [
              { boot.kernel.sysctl."vm.swappiness" = 10; }
            ]).nixos.config;
        net =
          refuses "sysctls alone"
            (image [ { boot.kernel.sysctl."net.ipv4.ip_forward" = 1; } ]).nixos.config;
        shellsForbidden = c.system.forbiddenDependenciesRegexes != [ ];
        chalkbuildOCI = (image [ ]) ? oci;
      };
      expected = {
        isContainer = true;
        netOnly = true;
        global = true;
        net = false;
        shellsForbidden = true;
        chalkbuildOCI = false;
      };
    };
  # osCAOf is gone: no image carries a cluster's CA.
  testOSCAOfIsGone = {
    expr = flakeLib ? osCAOf;
    expected = false;
  };
  # osCA is no argument of mkImage any more.
  testMkImageRefusesOSCA = {
    expr =
      fails
        (mkImage {
          name = "node-metal";
          platform = "metal";
          osCA = builtins.toFile "secrets.pub.json" "{}";
        }).drvPath;
    expected = true;
  };
  # A plain image declares no materials; one that declares them names a flavor.
  testSecretsWithoutAFlavorFail = {
    expr =
      refuses "chalkos.secrets declares materials, but the image has no flavor; set chalkos.flavor"
        (mkImage {
          name = "plain-metal";
          platform = "metal";
          modules = [ { chalkos.secrets.materials.token.type = "random"; } ];
        }).nixos.config;
    expected = true;
  };
  testUnknownMaterialTypeFails = {
    expr =
      fails
        (acmedb [ { chalkos.secrets.materials.token.type = "x509"; } ]).chalkos.secrets.materials;
    expected = true;
  };
  testNodeIssuerSharedWithoutKeyFails = {
    expr =
      refuses "chalkos.secrets.shares[0]: nodeIssuer is core material a flavor shares only with key"
        (acmedb [
          {
            chalkos.secrets.shares = [
              {
                to = flakeLib.cel "true";
                trust = [ "nodeIssuer" ];
              }
            ];
          }
        ]);
    expected = true;
  };
  testShareOfAnUndeclaredMaterialFails = {
    expr =
      refuses "chalkos.secrets.shares[0]: nope is declared neither as a material nor as a leaf"
        (acmedb [
          {
            chalkos.secrets.shares = [
              {
                to = flakeLib.cel "true";
                key = [ "nope" ];
              }
            ];
          }
        ]);
    expected = true;
  };
  testLeafFromANonCAFails = {
    expr =
      refuses "chalkos.secrets.leaves.replication: from names clusterToken, which is no x509-ca material"
        (acmedb [
          {
            chalkos.secrets = {
              materials.clusterToken.type = "random";
              leaves.replication = {
                from = "clusterToken";
                subject.commonName = flakeLib.cel "node.name";
                usages = [ "server" ];
                lifetime = "90d";
              };
            };
          }
        ]);
    expected = true;
  };
  testGrantToAnUndeclaredMaterialFails = {
    expr =
      refuses
        "chalkos.secrets.grantTo.acmedb.service: nope is declared neither as a material nor as a leaf"
        (acmedb [ { chalkos.secrets.grantTo."acmedb.service" = [ "nope" ]; } ]);
    expected = true;
  };
  # A hook program gets the materials it names, declared ones and node, in hooks.json.
  testHookMaterials = {
    expr = {
      undeclared =
        fails
          (acme [
            acmeFlavor
            {
              chalkos.hooks.x = flakeLib.hook {
                program = "/bin/x";
                materials = [ "nope" ];
              };
            }
          ]).environment.etc."chalkos/hooks.json".source;
      spec =
        (builtins.fromJSON (
          builtins.readFile
            (acme [
              acmeFlavor
              {
                chalkos.hooks.x = flakeLib.hook {
                  program = "/bin/x";
                  materials = [ "node" ];
                };
              }
            ]).system.build.chalkosHooksSpec
        )).x.materials;
    };
    expected = {
      undeclared = true;
      spec = [ "node" ];
    };
  };
  # A unit may be granted node, the node's own certificate, which no material may be called.
  testGrantToNode = {
    expr = {
      grant = refuses "chalkos.secrets.grantTo.acmedb.service: node is declared" (acmedb [
        { chalkos.secrets.grantTo."acmedb.service" = [ "node" ]; }
      ]);
      material = refuses "chalkos.secrets.materials.node: the name is core material's" (acmedb [
        { chalkos.secrets.materials.node.type = "random"; }
      ]);
    };
    expected = {
      grant = false;
      material = true;
    };
  };
  # A unit granted materials loads them as credentials from the directory chalkd writes for it, and
  # the image's build checks that it runs something.
  testGrantToAddsTheCredentials = {
    expr =
      let
        c = acmedb [
          {
            chalkos.secrets.materials.clusterToken.type = "random";
            chalkos.secrets.grantTo."acmedb.service" = [ "clusterToken" ];
            systemd.services.acmedb.serviceConfig.ExecStart = "/bin/true";
          }
        ];
        check = lib.findFirst (
          d: lib.hasInfix "chalkos-material-grants-check" d.name
        ) null c.chalkos.imageDirectory.checks;
      in
      {
        inherit (c.systemd.services.acmedb.serviceConfig) LoadCredential SetCredential;
        checked = check != null && lib.hasInfix "acmedb.service" check.buildCommand;
      };
    expected = {
      LoadCredential = [ "material:/run/chalkos/materials/acmedb.service" ];
      SetCredential = [ "material:none" ];
      checked = true;
    };
  };
  # The check fails the build for a granted unit that runs nothing.
  testGrantToAUnitThatRunsNothingFails = {
    expr =
      let
        c = acmedb [
          {
            chalkos.secrets.materials.clusterToken.type = "random";
            chalkos.secrets.grantTo."nope.service" = [ "clusterToken" ];
          }
        ];
        check = lib.findFirst (
          d: lib.hasInfix "chalkos-material-grants-check" d.name
        ) null c.chalkos.imageDirectory.checks;
      in
      lib.hasInfix "grants materials to $unit, which runs nothing" check.buildCommand;
    expected = true;
  };
  # A third party's declarations, as docs/build/pass-secrets.md shows them, render as declared.
  testSecretsJSONOfAThirdParty = {
    expr = etcJSON "secrets.json" (acmedb [
      {
        chalkos.secrets = {
          materials.replicationCA = {
            type = "x509-ca";
            subject.commonName = "acmedb replication";
            lifetime = "5y";
          };
          materials.clusterToken = {
            type = "random";
            bytes = 32;
          };
          leaves.replication = {
            from = "replicationCA";
            subject.commonName = flakeLib.cel "node.name";
            dnsNames = flakeLib.cel "[node.name]";
            usages = [
              "server"
              "client"
            ];
            lifetime = "90d";
            renewBefore = "30d";
          };
          shares = [
            {
              to = flakeLib.cel "role.voter";
              trust = [ "replicationCA" ];
              key = [ "clusterToken" ];
              leaves = [ "replication" ];
            }
          ];
          grantTo."acmedb.service" = [
            "replicationCA"
            "clusterToken"
            "replication"
          ];
        };
      }
    ]);
    expected = {
      apiVersion = "secrets.chalkos.dev/v1alpha1";
      flavor = "acmedb";
      materials = {
        replicationCA = {
          type = "x509-ca";
          subject = {
            commonName = "acmedb replication";
            organizations = [ ];
          };
          algorithm = "ecdsa-p256";
          lifetime = "5y";
        };
        clusterToken = {
          type = "random";
          bytes = 32;
        };
      };
      leaves.replication = {
        from = "replicationCA";
        subject = {
          commonName = "node.name";
          organizations = [ ];
        };
        dnsNames = "[node.name]";
        usages = [
          "server"
          "client"
        ];
        lifetime = "90d";
        renewBefore = "30d";
      };
      shares = [
        {
          to = "role.voter";
          key = [ "clusterToken" ];
          trust = [ "replicationCA" ];
          leaves = [ "replication" ];
        }
      ];
      grantTo."acmedb.service" = [
        "replicationCA"
        "clusterToken"
        "replication"
      ];
    };
  };
  # An x509-ca that asks to be cross-signed says so in secrets.json; one that does not says
  # nothing.
  testSecretsJSONOfCrossSign = {
    expr =
      lib.mapAttrs (_: m: m.crossSign or null)
        (etcJSON "secrets.json" (acmedb [
          {
            chalkos.secrets.materials = {
              servingCA = {
                type = "x509-ca";
                subject.commonName = "acmedb serving";
                crossSign = true;
              };
              replicationCA = {
                type = "x509-ca";
                subject.commonName = "acmedb replication";
              };
            };
          }
        ])).materials;
    expected = {
      servingCA = true;
      replicationCA = null;
    };
  };
  # crossSign applies to an x509-ca alone.
  testCrossSignOfARandomFails = {
    expr = refuses "chalkos.secrets.materials.token: crossSign applies to an x509-ca alone" (acmedb [
      {
        chalkos.secrets.materials.token = {
          type = "random";
          crossSign = true;
        };
      }
    ]);
    expected = true;
  };
  # cel "…" marks a CEL expression; cel's helpers stay usable beside it.
  testCelIsCallable = {
    expr = {
      expression = (flakeLib.cel "node.name").__cel;
      specs = lib.isString (flakeLib.cel.specs "config" "v1" "Kind");
    };
    expected = {
      expression = "node.name";
      specs = true;
    };
  };
  # mkImage evaluates the image with the nixpkgs and the module arguments given, adds chalkosLib
  # to those arguments and leaves nixpkgs's lib as it is.
  testMkImageUsesItsNixpkgs = {
    expr =
      let
        n =
          (mkImage {
            name = "node-metal";
            platform = "metal";
            nixpkgs.lib = lib // {
              nixosSystem = args: {
                marker = "custom";
                config.system.build.chalkosImage = { };
                inherit (args) specialArgs;
                passesLib = args ? lib;
              };
            };
            specialArgs.answer = 42;
          }).nixos;
      in
      {
        inherit (n) marker passesLib;
        inherit (n.specialArgs) answer;
        chalkosLib = n.specialArgs.chalkosLib ? mkOption;
      };
    expected = {
      marker = "custom";
      passesLib = false;
      answer = 42;
      chalkosLib = true;
    };
  };
  # An image's modules get chalkosLib, without the functions that build images, and nixpkgs's lib,
  # without a chalkos attribute.
  testImageModulesGetChalkosLib = {
    expr =
      builtins.fromJSON
        (worker [
          (
            { chalkosLib, lib, ... }:
            {
              environment.etc."chalkos-test/lib.json".text = builtins.toJSON {
                libChalkos = lib ? chalkos;
                mkOption = chalkosLib ? mkOption;
                mkImage = chalkosLib ? mkImage;
              };
            }
          )
        ]).environment.etc."chalkos-test/lib.json".text;
    expected = {
      libChalkos = false;
      mkOption = true;
      mkImage = false;
    };
  };
  # mkImage refuses a module argument of the user's named chalkosLib.
  testMkImageRefusesChalkosLibArgument = {
    expr =
      fails
        (mkImage {
          name = "node-metal";
          platform = "metal";
          specialArgs.chalkosLib = flakeLib;
        }).nixos.config.chalkos.image.name;
    expected = true;
  };
  # The flake's lib holds chalkosLib's helpers besides the functions that build images, usable
  # outside an image.
  testFlakeLibOutsideAnImage = {
    expr = {
      images = lib.all (n: flakeLib ? ${n}) [
        "mkImage"
        "mkImages"
        "mkInstaller"
        "selectImages"
        "ociOf"
        "nixosOf"
        "testsOf"
      ];
      rules =
        (flakeLib.mkOption {
          type = lib.types.str;
          rules = [
            {
              rule = "self == oldSelf";
              message = "immutable";
            }
          ];
        })."x-chalkos-rules";
      template = flakeLib.render.template ../../modules/testing/greeting.tmpl;
    };
    expected = {
      images = true;
      rules = [
        {
          rule = "self == oldSelf";
          message = "immutable";
        }
      ];
      template.template = ../../modules/testing/greeting.tmpl;
    };
  };
  testImageRunsChalkd = {
    expr =
      let
        services = w.systemd.services;
      in
      {
        chalkd = services.chalkd.wantedBy;
        config = services.chalkos-config.before;
        # chalkd opens no packet sockets, and no capability is taken away.
        packets = lib.elem "AF_PACKET" services.chalkd.serviceConfig.RestrictAddressFamilies;
        capabilities =
          services.chalkd.serviceConfig ? CapabilityBoundingSet || services.chalkd.serviceConfig ? User;
      };
    expected = {
      packets = false;
      capabilities = false;
      chalkd = [ "multi-user.target" ];
      config = [
        "sysinit.target"
        "network-pre.target"
        "systemd-networkd.service"
      ];
    };
  };
  # Nodes and the installer resolve names through DNS alone: systemd-resolved answers no LLMNR or
  # multicast DNS queries on their links.
  testNodesResolveNoLinkLocalNames = {
    expr =
      let
        i = workerImages;
        conf = config: lib.splitString "\n" config.environment.etc."systemd/resolved.conf".text;
      in
      map
        (lines: {
          llmnr = lib.elem "LLMNR=false" lines;
          mdns = lib.elem "MulticastDNS=false" lines;
        })
        [
          (conf i.worker-metal.nixos.config)
          (conf i.installer.nixos.config)
        ];
    expected = lib.replicate 2 {
      llmnr = true;
      mdns = true;
    };
  };
  # The bootstrap CA is an argument of mkImage, which every image and the installer carry as a
  # file; the images have no setting of it besides chalkos.maintenance.bootstrapCA.
  testImagesCarryBootstrapCA = {
    expr =
      let
        withCA = mkImage {
          name = "worker-metal";
          platform = "metal";
          bootstrapCA = builtins.toFile "bootstrap-ca.pem" "PEM";
        };
      in
      {
        withoutCA = w.environment.etc ? "chalkos/bootstrap-ca.pem";
        withCA = withCA.nixos.config.environment.etc ? "chalkos/bootstrap-ca.pem";
        setting = withCA.nixos.config.chalkos ? bootstrapCA;
      };
    expected = {
      withoutCA = false;
      withCA = true;
      setting = false;
    };
  };
  # chalkd pulls images over HTTPS with Go's crypto/x509, which reads the system trust store at
  # /etc/ssl/certs/ca-certificates.crt, on the nodes for upgrades and on the installer for installs.
  testImageHasTheCABundle = {
    expr =
      let
        i = workerImages;
        has = config: config.environment.etc ? "ssl/certs/ca-certificates.crt";
      in
      {
        node = has i.worker-metal.nixos.config;
        installer = has i.installer.nixos.config;
      };
    expected = {
      node = true;
      installer = true;
    };
  };
  testChrony = {
    expr =
      let
        summary = c: {
          chrony = c.services.chrony.enable;
          timesyncd = c.services.timesyncd.enable;
          servers = c.services.chrony.servers;
          sourcedirs = lib.filter (lib.hasPrefix "sourcedir") (
            lib.splitString "\n" c.services.chrony.extraConfig
          );
          dhcpPath = c.systemd.paths ? chalkos-chrony-dhcp;
          # The servers DHCP announced at boot are read once networkd is up, not only on a change.
          dhcpAtBoot =
            c.systemd.services ? chalkos-chrony-dhcp
            && lib.elem "multi-user.target" c.systemd.services.chalkos-chrony-dhcp.wantedBy
            && lib.elem "systemd-networkd.service" c.systemd.services.chalkos-chrony-dhcp.after;
          dhcpDir = lib.elem "d /run/chalkos/chrony-dhcp 0755 root root - -" c.systemd.tmpfiles.rules;
          dhcpGrant = (etcJSON "services.json" c).chalkos-chrony-dhcp.kinds;
          dhcpReadsConfig = lib.hasSuffix "/bin/chalkd chrony-dhcp /run/chalkos/chrony-dhcp/dhcp.sources" c.systemd.services.chalkos-chrony-dhcp.serviceConfig.ExecStart;
          # Active after it ran, so chalkd's try-restart runs it again; a link's change restarts it.
          dhcpRerunsOnChange =
            c.systemd.services.chalkos-chrony-dhcp.serviceConfig.RemainAfterExit
            && c.systemd.paths.chalkos-chrony-dhcp.pathConfig.Unit == "chalkos-chrony-dhcp-links.service"
            && lib.hasSuffix "systemctl restart chalkos-chrony-dhcp.service" c.systemd.services.chalkos-chrony-dhcp-links.serviceConfig.ExecStart;
          # A burst of link changes, as a CNI's interfaces bring at boot, starts the units more
          # often than systemd's default limits allow; none of the three may fail for it.
          dhcpUnlimited =
            c.systemd.paths.chalkos-chrony-dhcp.pathConfig.TriggerLimitIntervalSec == 0
            && c.systemd.services.chalkos-chrony-dhcp-links.startLimitIntervalSec == 0
            && c.systemd.services.chalkos-chrony-dhcp.startLimitIntervalSec == 0;
          chalkdHasChronyc = lib.elem c.services.chrony.package c.systemd.services.chalkd.path;
          # chrony's effect, on its output, runs chalkd from chalkd's PATH, which leaves a chronyd
          # that does not run.
          reloadSources =
            (etcJSON "effects.json" c).chrony == {
              outputs = [ "chrony" ];
              kinds = [ ];
              run = [
                "chalkd"
                "chrony-reload-sources"
              ];
              reload = [ ];
              restart = [ ];
              start = false;
              when = "";
              hint = null;
            }
            && hasPackage "chalkd" c.systemd.services.chalkd.path;
          # chronyd checks the output chrony, whose examples are tests of the image.
          output = {
            check = lib.hasInfix "/bin/chalkos-render check chrony /nix/store/" c.chalkos.outputs.chrony.check;
            tests = lib.filter (lib.hasPrefix "chrony-") (lib.attrNames c.chalkos.tests);
          };
          chalkdProtectsClock = c.systemd.services.chalkd.serviceConfig.ProtectClock;
        };
      in
      # The units are always there; TimeSync.spec.dhcp decides at runtime.
      summary w;
    expected = {
      chrony = true;
      timesyncd = false;
      servers = [ ];
      sourcedirs = [
        "sourcedir /run/chalkos/outputs/chrony"
        "sourcedir /run/chalkos/chrony-dhcp"
      ];
      dhcpPath = true;
      dhcpAtBoot = true;
      dhcpDir = true;
      dhcpGrant = [ "TimeSync" ];
      dhcpReadsConfig = true;
      dhcpRerunsOnChange = true;
      dhcpUnlimited = true;
      chalkdHasChronyc = true;
      reloadSources = true;
      output = {
        check = true;
        tests = [
          "chrony-empty"
          "chrony-servers"
        ];
      };
      chalkdProtectsClock = true;
    };
  };
  # The renewal hook of chalkd exists on the test image alone.
  testRenewalHookOnTestImagesOnly = {
    expr =
      let
        hook = c: c.systemd.services.chalkd.environment ? CHALKD_TEST_RENEW_ON_APPLY_CONFIG;
      in
      {
        image = hook w;
        testImage = hook (worker [ ../../modules/testing/test-image.nix ]);
      };
    expected = {
      image = false;
      testImage = true;
    };
  };
  # The installer's modules reach its image.
  testInstallerModules = {
    expr =
      let
        i = mkInstaller {
          modules = [
            {
              systemd.network.networks."10-uplink" = {
                matchConfig.MACAddress = "52:54:00:12:34:56";
                address = [ "10.0.0.5/24" ];
              };
              chalkos.kernel.moduleGroups = [ "wireless" ];
            }
          ];
        };
        inherit (i.nixos) config;
      in
      {
        uplink = config.systemd.network.networks."10-uplink".matchConfig.MACAddress;
        wireless = lib.elem "wireless" config.chalkos.kernel.moduleGroups;
        image = i.drvPath == config.system.build.chalkosInstaller.drvPath;
      };
    expected = {
      uplink = "52:54:00:12:34:56";
      wireless = true;
      image = true;
    };
  };
  # Booted from a CD-ROM, the installer's partitions come from the one loop device systemd's udev
  # rules attach to it, systemd-loop@.service of systemd 261 and later: a loop device of the
  # installer's own rules would be a second one, and the ESP would not mount when dm-verity took
  # the store from one and its hash tree from the other.
  testInstallerAttachesNoLoopDevice = {
    expr =
      let
        config = installer [ ];
      in
      {
        initrdRules = lib.hasInfix "losetup" config.boot.initrd.services.udev.rules;
        rules = lib.hasInfix "losetup" config.services.udev.extraRules;
        systemdLoop = lib.versionAtLeast config.boot.initrd.systemd.package.version "261";
      };
    expected = {
      initrdRules = false;
      rules = false;
      systemdLoop = true;
    };
  };
  # Only the kvm image runs the guest agent, and only under KVM.
  testPlatformImages = {
    expr =
      let
        i = workerImages;
        summary = c: {
          guestAgent = c.services.qemuGuest.enable;
          condition = c.systemd.services.qemu-guest-agent.unitConfig.ConditionVirtualization or null;
        };
      in
      {
        metal = summary i.worker-metal.nixos.config;
        kvm = summary i.worker-kvm.nixos.config;
      };
    expected = {
      metal = {
        guestAgent = false;
        condition = null;
      };
      kvm = {
        guestAgent = true;
        condition = "kvm";
      };
    };
  };
  # The kernel's consoles: metal, a platform of the arguments' own and the installer put the
  # screen last, kvm has the first serial port alone, and an image or the installer may choose
  # another order. Two plain lists conflict, and lib.mkForce overrides one. A console= of
  # boot.kernelParams's own is refused, as are an empty list and an entry that is no device and
  # options; an entry may have several options, as uart8250's takes them.
  testConsoles = {
    expr =
      let
        i = workerImages;
        esxi =
          (mkImage {
            name = "worker-esxi";
            platform = "esxi";
          }).nixos.config;
        serialLast = [
          "tty0"
          "ttyS0,115200"
        ];
        consoles = c: lib.filter (lib.hasPrefix "console=") c.boot.kernelParams;
        refused = refuses "boot.kernelParams holds console= entries of its own";
        # The worker of a platform r650 whose own module sets the consoles plainly, with the
        # image's module given.
        onR650 =
          module:
          (mkImage {
            name = "worker-r650";
            platform = "r650";
            modules = [
              {
                chalkos.consoles = [
                  "ttyS1,115200"
                  "tty0"
                ];
              }
              module
            ];
          }).nixos.config;
      in
      {
        metal = consoles i.worker-metal.nixos.config;
        kvm = consoles i.worker-kvm.nixos.config;
        esxi = consoles esxi;
        installer = consoles i.installer.nixos.config;
        serialLast = consoles (worker [ { chalkos.consoles = serialLast; } ]);
        installerSerialLast = consoles (installer [ { chalkos.consoles = serialLast; } ]);
        stray = refused (worker [ { boot.kernelParams = [ "console=ttyS1,115200" ]; } ]);
        plain = refused w;
        empty = fails (worker [ { chalkos.consoles = [ ]; } ]).chalkos.consoles;
        notADevice = fails (worker [ { chalkos.consoles = [ "ttyS0 quiet" ]; } ]).chalkos.consoles;
        # Two modules' plain lists conflict; lib.mkForce overrides the other's.
        twice = fails (onR650 { chalkos.consoles = serialLast; }).chalkos.consoles;
        forced = consoles (onR650 {
          chalkos.consoles = lib.mkForce serialLast;
        });
        uart = consoles (worker [
          {
            chalkos.consoles = [
              "uart8250,mmio32,0xfe215040"
              "tty0"
            ];
          }
        ]);
      };
    expected = {
      metal = [
        "console=ttyS0,115200"
        "console=tty0"
      ];
      kvm = [ "console=ttyS0,115200" ];
      esxi = [
        "console=ttyS0,115200"
        "console=tty0"
      ];
      installer = [
        "console=ttyS0,115200"
        "console=tty0"
      ];
      serialLast = [
        "console=tty0"
        "console=ttyS0,115200"
      ];
      installerSerialLast = [
        "console=tty0"
        "console=ttyS0,115200"
      ];
      stray = true;
      plain = false;
      empty = true;
      notADevice = true;
      twice = true;
      forced = [
        "console=tty0"
        "console=ttyS0,115200"
      ];
      uart = [
        "console=uart8250,mmio32,0xfe215040"
        "console=tty0"
      ];
    };
  };
  # /dev/console is the last kernel console. While that is tty0 or tty1 and the console runs on
  # tty1, chalkd's unit leaves /dev/console out, so its lines do not run over the console, which
  # shows the fingerprint and the addresses. Otherwise /dev/console gets them.
  testChalkdOutput = {
    expr =
      let
        i = workerImages;
        output =
          c:
          lib.unique [
            c.systemd.services.chalkd.serviceConfig.StandardOutput
            c.systemd.services.chalkd.serviceConfig.StandardError
          ];
        on = consoles: output (worker [ { chalkos.consoles = consoles; } ]);
      in
      {
        metal = output i.worker-metal.nixos.config;
        kvm = output i.worker-kvm.nixos.config;
        installer = output i.installer.nixos.config;
        serialLast = on [
          "tty0"
          "ttyS0,115200"
        ];
        screenAlone = on [ "tty1" ];
        otherTerminal = on [
          "ttyS0,115200"
          "tty2"
        ];
        noConsole = output (worker [ { chalkos.console.enable = false; } ]);
      };
    expected = {
      metal = [ "journal" ];
      kvm = [ "journal+console" ];
      installer = [ "journal" ];
      serialLast = [ "journal+console" ];
      screenAlone = [ "journal" ];
      otherTerminal = [ "journal+console" ];
      noConsole = [ "journal+console" ];
    };
  };
  # While the last kernel console is a virtual terminal, chalkos-serial-log@ copies chalkd's lines
  # from the journal to each serial port of the list, whether the console runs or not: ttyS*,
  # ttyAMA* and hvc* among them; a uart8250 entry names no device file. A serial port last gets
  # them through /dev/console, and a port without a UART starts no copy.
  testSerialLog = {
    expr =
      let
        i = workerImages;
        copies = c: lib.filter (lib.hasPrefix "chalkos-serial-log@") c.systemd.targets.multi-user.wants;
        on = consoles: copies (worker [ { chalkos.consoles = consoles; } ]);
        unit = i.worker-metal.nixos.config.systemd.services."chalkos-serial-log@";
      in
      {
        metal = copies i.worker-metal.nixos.config;
        kvm = copies i.worker-kvm.nixos.config;
        installer = copies i.installer.nixos.config;
        serialLast = on [
          "tty0"
          "ttyS0,115200"
        ];
        twoPorts = on [
          "ttyS1,115200"
          "ttyS0"
          "tty0"
        ];
        screenAlone = on [ "tty0" ];
        noConsole = copies (worker [ { chalkos.console.enable = false; } ]);
        otherPorts = on [
          "ttyAMA0,115200"
          "hvc0"
          "uart8250,mmio32,0xfe215040"
          "tty1"
        ];
        unit = {
          condition = unit.unitConfig.ConditionPathExists;
          typeZero = lib.hasSuffix "/bin/grep -qsvx 0 /sys/class/tty/%i/type" unit.serviceConfig.ExecCondition;
          follows = lib.tail (lib.splitString " " unit.serviceConfig.ExecStart);
          inherit (unit.serviceConfig)
            StandardInput
            StandardOutput
            TTYPath
            TTYVHangup
            Restart
            CapabilityBoundingSet
            ;
        };
        noTemplate =
          (worker [ { chalkos.consoles = [ "ttyS0,115200" ]; } ]).systemd.services ? "chalkos-serial-log@";
      };
    expected = {
      metal = [ "chalkos-serial-log@ttyS0.service" ];
      kvm = [ ];
      installer = [ "chalkos-serial-log@ttyS0.service" ];
      serialLast = [ ];
      twoPorts = [
        "chalkos-serial-log@ttyS1.service"
        "chalkos-serial-log@ttyS0.service"
      ];
      screenAlone = [ ];
      noConsole = [ "chalkos-serial-log@ttyS0.service" ];
      otherPorts = [
        "chalkos-serial-log@ttyAMA0.service"
        "chalkos-serial-log@hvc0.service"
      ];
      unit = {
        condition = "/sys/class/tty/%i";
        typeZero = true;
        follows = [
          "--follow"
          "--boot"
          "--lines=all"
          "--no-pager"
          "--output=cat"
          "--cursor-file=/run/chalkos-serial-log/%i.cursor"
          "_SYSTEMD_UNIT=chalkd.service"
        ];
        StandardInput = "null";
        StandardOutput = "tty";
        TTYPath = "/dev/%i";
        TTYVHangup = false;
        Restart = "always";
        CapabilityBoundingSet = "";
      };
      noTemplate = false;
    };
  };
  # The guest agent answers what the host asks about the node and shuts it down; it runs no
  # commands and touches no files. It shuts the node down with systemd's commands, which it runs
  # from /sbin, a read-only tmpfs of its own: when an image has links below /usr, /sbin leads to
  # /usr/sbin.
  testGuestAgentRestricted =
    let
      config = workerImages.worker-kvm.nixos.config;
      service = config.systemd.services.qemu-guest-agent.serviceConfig;
    in
    {
      expr = {
        rpcs = lib.splitString "," (lib.head (builtins.match ".*--allow-rpcs=([^ ]*).*" service.ExecStart));
        sbin = service.BindReadOnlyPaths or [ ];
        sbinTmpfs = service.TemporaryFileSystem or null;
      };
      expected = {
        rpcs = [
          "guest-sync-delimited"
          "guest-sync"
          "guest-ping"
          "guest-info"
          "guest-get-osinfo"
          "guest-get-host-name"
          "guest-get-time"
          "guest-get-timezone"
          "guest-network-get-interfaces"
          "guest-shutdown"
        ];
        sbin = map (b: "${config.systemd.package}/bin/${b}:/sbin/${b}") [
          "poweroff"
          "halt"
          "reboot"
          "shutdown"
        ];
        sbinTmpfs = "/sbin:ro";
      };
    };
  # A kvm image finds its disks at boot: the initrd loads virtio's PCI transport and its block and
  # SCSI drivers, for the image the lab template's nodes run. A metal image leaves them out, as
  # real machines have no virtio disks.
  testKvmInitrdVirtio = {
    expr =
      let
        i = workerImages;
        virtio =
          platform:
          lib.sort lib.lessThan (
            lib.unique (
              lib.filter (lib.hasPrefix "virtio")
                i."worker-${platform}".nixos.config.boot.initrd.availableKernelModules
            )
          );
      in
      {
        kvm = virtio "kvm";
        metal = virtio "metal";
      };
    expected =
      let
        drivers = [
          "virtio_blk"
          "virtio_pci"
          "virtio_scsi"
        ];
      in
      {
        kvm = drivers;
        metal = [ ];
      };
  };
  # A platform other than metal and kvm is one of the image's modules alone. An image overrides a
  # value its platform's modules set by priority, as module order does not: lib.mkForce for a value
  # the platform defines plainly, lib.mkOverride below 50 for the guest agent's ExecStart, which
  # kvm forces. Both add to a list.
  testCustomPlatform = {
    expr =
      let
        esxi =
          (mkImage {
            name = "worker-esxi";
            platform = "esxi";
            modules = [ { services.openssh.enable = true; } ];
          }).nixos.config;
        kvm =
          (mkImage {
            name = "worker-kvm";
            platform = "kvm";
            modules = [
              {
                boot.kernelParams = [ "image" ];
                systemd.services.qemu-guest-agent.serviceConfig.ExecStart = lib.mkOverride 49 "image-agent";
              }
            ];
          }).nixos.config;
      in
      {
        esxi = esxi.services.openssh.enable;
        esxiPlatform = esxi.system.nixos.extraOSReleaseArgs.CHALKOS_PLATFORM;
        kvm = kvm.services.openssh.enable;
        kernelParams = lib.sort lib.lessThan (
          lib.filter (p: p == "image" || p == "console=ttyS0,115200") kvm.boot.kernelParams
        );
        agent = kvm.systemd.services.qemu-guest-agent.serviceConfig.ExecStart;
      };
    expected = {
      esxi = true;
      esxiPlatform = "esxi";
      kvm = false;
      kernelParams = [
        "console=ttyS0,115200"
        "image"
      ];
      agent = "image-agent";
    };
  };
  # The installer runs chalkd in installer mode and belongs to no platform, whatever its modules
  # say.
  testInstallerEssentials =
    let
      build = modules: (installer modules).system.build.chalkosInstaller.drvPath;
    in
    {
      expr = {
        chalkd = fails (build [ { systemd.services.chalkd.enable = false; } ]);
        mode = fails (build [
          { systemd.services.chalkd.environment.CHALKD_INSTALLER = lib.mkForce "0"; }
        ]);
        platform = fails (build [ { chalkos.platform.name = "kvm"; } ]);
      };
      expected = {
        chalkd = true;
        mode = true;
        platform = true;
      };
    };
  testStateHasItsOwnPartitionType = {
    expr = w.systemd.repart.partitions."50-state".Type;
    expected = "480b7842-1236-1abb-0339-e5503b43122a";
  };
  # An image carries the base groups of kernel modules plus what it adds; the initrd takes its
  # modules from the same tree, and a module the image loads must be in it. The tree is the
  # image's only one: it holds the modules of boot.extraModulePackages too, and every module of the
  # kernel with allModules. The build check kernel-modules runs the
  # filter and the check.
  testKernelModules = {
    expr =
      let
        c = w;
        gpu = worker [
          {
            chalkos.kernel.moduleGroups = [ "gpu" ];
            chalkos.kernel.extraModules = [ "kvm_amd" ];
          }
        ];
        all = worker [ { chalkos.kernel.allModules = true; } ];
        extraPackage = worker [
          (
            { config, ... }:
            {
              boot.extraModulePackages = [ config.boot.kernelPackages.v4l2loopback ];
            }
          )
        ];
        tree = c: c.system.build.chalkosKernelModules;
        check = c.system.build.chalkosKernelModulesCheck;
        loaded = lib.splitString "\n" check.loaded;
      in
      {
        groups = lib.sort lib.lessThan (lib.unique c.chalkos.kernel.moduleGroups);
        gpuDirectory = map (c: lib.elem "drivers/gpu" (tree c).directories) [
          c
          gpu
        ];
        extra = lib.elem "kvm_amd" (tree gpu).names;
        # The image's module tree is made of the filtered tree alone, not of the kernel's or of
        # the out-of-tree module packages.
        filtered =
          map (c: (tree c) ? directories && map toString c.system.modulesTree.paths == [ "${tree c}" ])
            [
              c
              extraPackage
              all
            ];
        extras =
          map toString (tree extraPackage).extras == [
            "${extraPackage.boot.kernelPackages.v4l2loopback}"
          ];
        all = (tree all).directories;
        loadsChecked = lib.all (m: lib.elem m loaded) (
          c.boot.kernelModules ++ c.boot.initrd.kernelModules ++ c.boot.initrd.availableKernelModules
        );
      };
    expected = {
      groups = [
        "filesystems"
        "firewall"
        "network"
        "platform"
        "storage"
        "virtualisation"
      ];
      gpuDirectory = [
        false
        true
      ];
      extra = true;
      filtered = [
        true
        true
        true
      ];
      extras = true;
      all = [ "." ];
      loadsChecked = true;
    };
  };
  # The groups of kernel modules are declared by the modules that need them: every image carries
  # the base firewall's. A group no module declares is refused.
  testKernelModuleGroups = {
    expr = {
      groups = lib.sort lib.lessThan (lib.unique w.chalkos.kernel.moduleGroups);
      firewall = w.chalkos.kernel.groups.firewall.directories;
      unknownTree =
        (builtins.tryEval
          (worker [ { chalkos.kernel.moduleGroups = [ "chalkos-nothing" ]; } ])
          .system.build.chalkosKernelModules.drvPath
        ).success;
    };
    expected = {
      groups = [
        "filesystems"
        "firewall"
        "network"
        "platform"
        "storage"
        "virtualisation"
      ];
      firewall = [
        "net/netfilter"
        "net/ipv4/netfilter"
        "net/ipv6/netfilter"
      ];
      unknownTree = false;
    };
  };
  # The tools nodes run, without what they never do: xfs_scrub.
  testTrimmedTools = {
    expr =
      let
        xfsprogs = lib.findFirst (p: lib.getName p == "xfsprogs") null w.systemd.services.chalkd.path;
      in
      {
        scrub = lib.elem "--enable-scrub=no" xfsprogs.configureFlags;
        python = hasPackage "python3" xfsprogs.buildInputs;
        icu = hasPackage "icu4c" (
          xfsprogs.buildInputs ++ xfsprogs.propagatedBuildInputs ++ xfsprogs.nativeBuildInputs
        );
        # NixOS would generate xfs_scrub_all with a PATH alone.
        scrubUnit = lib.elem "xfs_scrub_all.service" w.systemd.suppressedSystemUnits;
      };
    expected = {
      scrub = true;
      python = false;
      icu = false;
      scrubUnit = true;
    };
  };
  # The node's addresses settle after network-online.target by default, and after the units of
  # extensions that add addresses.
  testNodeAddressesTarget = {
    expr =
      let
        # An extension announcing addresses, as a BGP daemon would.
        announcer = {
          systemd.services.announcer = {
            before = [ "chalkos-node-addresses.target" ];
            wantedBy = [ "chalkos-node-addresses.target" ];
            serviceConfig.ExecStart = "/bin/true";
          };
        };
        config = worker [ announcer ];
        target = config.systemd.targets.chalkos-node-addresses;
      in
      {
        targetAfter = target.after;
        targetWants = target.wants;
        extension =
          lib.elem "chalkos-node-addresses.target"
            config.systemd.units."announcer.service".wantedBy;
        # The unit is ordered before the target, so a unit after the target sees its addresses.
        extensionBefore =
          lib.hasInfix "\nBefore=chalkos-node-addresses.target\n"
            config.systemd.units."announcer.service".text;
      };
    expected = {
      targetAfter = [ "network-online.target" ];
      targetWants = [ "network-online.target" ];
      extension = true;
      extensionBefore = true;
    };
  };
  # An image describes itself in os-release, with an empty IMAGE_VERSION. The build labels its
  # store partitions without a version; chalkosImage relabels slot A by the root hash.
  testImageDescribesItself = {
    expr =
      let
        c = worker [ { chalkos.upgrade.bootTries = 1; } ];
      in
      {
        osRelease = lib.filterAttrs (
          k: _: lib.hasPrefix "CHALKOS_" k || k == "IMAGE_VERSION"
        ) c.system.nixos.extraOSReleaseArgs;
        labels = map (p: p.repartConfig.Label) [
          c.image.repart.partitions."10-store-verity"
          c.image.repart.partitions."20-store"
        ];
      };
    expected = {
      osRelease = {
        IMAGE_VERSION = "";
        CHALKOS_IMAGE = "worker-metal";
        CHALKOS_PLATFORM = "metal";
        CHALKOS_BOOT_TRIES = "1";
      };
      labels = [
        "store-verity"
        "store"
      ];
    };
  };
  # A boot the boot loader counts is blessed once the health check passes, within the image's
  # timeout.
  testHealthGate = {
    expr =
      let
        config = worker [ { chalkos.upgrade.healthTimeout = 30; } ];
        health = config.systemd.services.chalkos-health;
      in
      {
        inherit (health) requiredBy before;
        wait = lib.hasSuffix "/bin/chalkd health --wait 30" health.serviceConfig.ExecStart;
        timeout = health.serviceConfig.TimeoutStartSec;
        bless = config.systemd.units ? "systemd-bless-boot.service";
      };
    expected = {
      requiredBy = [ "boot-complete.target" ];
      before = [ "boot-complete.target" ];
      wait = true;
      timeout = 90;
      bless = true;
    };
  };
  # chalkd confirms a config's trial with the boot's health check, so it ignores the units the
  # image's check ignores; an image that ignores none sets nothing.
  testHealthIgnoreUnitsReachChalkd = {
    expr =
      let
        environment = c: c.systemd.services.chalkd.environment;
        ignoring = worker [
          {
            chalkos.upgrade.healthIgnoreUnits = [
              "a.service"
              "b.service"
            ];
          }
        ];
      in
      {
        units = (environment ignoring).CHALKD_HEALTH_IGNORE_UNITS or null;
        none = (environment w) ? CHALKD_HEALTH_IGNORE_UNITS;
      };
    expected = {
      units = "a.service b.service";
      none = false;
    };
  };
  # The units an image requires reach the boot's health check and chalkd; a unit the image does not
  # define is refused.
  testHealthUnits = {
    expr =
      let
        requiring = worker [
          {
            systemd.services.acme-agent.serviceConfig.ExecStart = "/bin/true";
            chalkos.upgrade.healthUnits = [ "acme-agent.service" ];
          }
        ];
      in
      {
        env = requiring.systemd.services.chalkd.environment.CHALKD_HEALTH_REQUIRE_UNITS or null;
        check = lib.hasInfix "--require-unit acme-agent.service" requiring.systemd.services.chalkos-health.serviceConfig.ExecStart;
        unknown = refuses "names nope.service, which the image defines no unit of" (worker [
          { chalkos.upgrade.healthUnits = [ "nope.service" ]; }
        ]);
      };
    expected = {
      env = "acme-agent.service";
      check = true;
      unknown = true;
    };
  };
  # chalkd's status reports a boot settled once the image's health timeout passed after the boot
  # started.
  testHealthTimeoutReachesChalkd = {
    expr =
      let
        timeout = c: c.systemd.services.chalkd.environment.CHALKD_HEALTH_TIMEOUT or null;
      in
      {
        default = timeout w;
        set = timeout (worker [ { chalkos.upgrade.healthTimeout = 30; } ]);
      };
    expected = {
      default = "300";
      set = "30";
    };
  };
  # An image has no version: chalkos orders boot entries by generation, so a node image or the
  # installer that sets system.image.version fails to build. The os-release the UKI carries names
  # an empty IMAGE_VERSION, without which systemd-boot would order entries by VERSION. The UKI
  # builds as chalkos.efi and the image as chalkos.raw, whose ESP holds the UKI as the first
  # generation.
  testImageHasNoVersion = {
    expr =
      let
        refused = refuses "chalkos orders boot entries by generation";
        node = w;
        osReleaseLines =
          c:
          lib.filter (l: lib.hasPrefix "IMAGE_" l || lib.hasPrefix "CHALKOS_" l) (
            lib.splitString "\n" c.environment.etc."os-release".text
          );
      in
      {
        node = refused (worker [ { system.image.version = "0.2.0"; } ]);
        installer = refused (installer [ { system.image.version = "0.2.0"; } ]);
        default = refused node || refused (installer [ ]);
        # The os-release file the UKI embeds, as its text; reading the built UKI's .osrel would
        # need the system built during evaluation.
        osRelease = osReleaseLines node;
        installerOSRelease = osReleaseLines (installer [ ]);
        ukiOSRelease = node.boot.uki.settings.UKI.OSRelease == "@${node.system.build.etc}/etc/os-release";
        inherit (node.system.boot.loader) ukiFile;
        inherit (node.image) fileName;
        inherit (node.image.repart.verityStore) ukiPath;
        installerFile = (installer [ ]).image.fileName;
        installerUKIPath = (installer [ ]).image.repart.verityStore.ukiPath;
      };
    expected = {
      node = true;
      installer = true;
      default = false;
      osRelease = [
        "CHALKOS_BOOT_TRIES=3"
        "CHALKOS_IMAGE=\"worker-metal\""
        "CHALKOS_PLATFORM=metal"
        "IMAGE_ID=chalkos"
        "IMAGE_VERSION=\"\""
      ];
      installerOSRelease = [
        "CHALKOS_BOOT_TRIES=3"
        "IMAGE_ID=\"chalkos-installer\""
        "IMAGE_VERSION=\"\""
      ];
      ukiOSRelease = true;
      ukiFile = "chalkos.efi";
      fileName = "chalkos.raw";
      ukiPath = "/EFI/Linux/chalkos_1.efi";
      installerFile = "chalkos-installer.raw";
      installerUKIPath = "/EFI/Linux/chalkos-installer_1.efi";
    };
  };
  # The image ID names the UKIs' boot entries, so a node image or the installer whose ID holds
  # other characters than lower-case letters, digits, ".", "_" and "-" fails to build: systemd-boot
  # lowercases only uncounted entry IDs, and a "+" starts the tries counter.
  testImageIDShape = {
    expr =
      let
        refused = refuses "system.image.id must consist of lower-case letters";
        id = id: worker [ { system.image.id = lib.mkForce id; } ];
      in
      {
        default = refused w || refused (installer [ ]);
        allowed = refused (id "chalkos.lab_2-x");
        upper = refused (id "Chalkos");
        plus = refused (id "chalkos+1");
        space = refused (id "chalk os");
        empty = refused (id "");
        installer = refused (installer [ { system.image.id = lib.mkForce "chalkos+installer"; } ]);
      };
    expected = {
      default = false;
      allowed = false;
      upper = true;
      plus = true;
      space = true;
      empty = true;
      installer = true;
    };
  };
  # mkImages gives its revision and tag to every image and the installer, which only metadata.json
  # reads and annotates the image's manifest with: the store, and so the root hash, is the same
  # without them. Both default to null.
  testMkImagesPassesProvenance = {
    expr =
      let
        node = {
          name = "node-metal";
          platform = "metal";
        };
        given = mkImages {
          revision = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
          tag = "v1.5.0";
          images = [ node ];
        };
        none = mkImage node;
      in
      {
        given = lib.mapAttrs (_: i: i.nixos.config.chalkos.provenance) given;
        none = none.nixos.config.chalkos.provenance;
        sameStore =
          given.node-metal.nixos.config.system.build.toplevel.drvPath
          == none.nixos.config.system.build.toplevel.drvPath;
        mistyped = fails (mkImage (node // { revision = 1; })).nixos.config.chalkos.provenance;
        annotations = given.node-metal.nixos.config.chalkos.imageDirectory.annotations;
        noAnnotations = none.nixos.config.chalkos.imageDirectory.annotations;
      };
    expected = {
      annotations = {
        "org.opencontainers.image.revision" = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
        "org.opencontainers.image.version" = "v1.5.0";
      };
      noAnnotations = { };
      given = {
        installer = {
          revision = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
          tag = "v1.5.0";
        };
        node-metal = {
          revision = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
          tag = "v1.5.0";
        };
      };
      none = {
        revision = null;
        tag = null;
      };
      sameStore = true;
      mistyped = true;
    };
  };
  # systemd-repart formats a vfat ESP with no less than 260 MiB, so a smaller one is refused.
  testESPMinimum = {
    expr = lib.genAttrs [
      "260M"
      "266240K"
      "0.25G"
      "a lot"
    ] (size: lib.all (a: a.assertion) (worker [ { chalkos.disk.espSize = size; } ]).assertions);
    expected = {
      "260M" = true;
      "266240K" = true;
      "0.25G" = false;
      "a lot" = false;
    };
  };
  # systemd-repart makes a new LUKS2-encrypted ext4 partition no smaller than 64 MiB, so a smaller
  # STATE is refused.
  testStateMinimum = {
    expr = lib.genAttrs [
      "64M"
      "65536K"
      "63M"
      "a lot"
    ] (size: lib.all (a: a.assertion) (worker [ { chalkos.disk.stateSize = size; } ]).assertions);
    expected = {
      "64M" = true;
      "65536K" = true;
      "63M" = false;
      "a lot" = false;
    };
  };
  # The ESP is mounted at /efi when used: upgrades write UKIs there, systemd-bless-boot renames
  # them, and systemd-boot-random-seed.service refreshes the boot loader's seed.
  testESPMount = {
    expr =
      let
        c = w;
      in
      {
        inherit (c.fileSystems."/efi") device fsType options;
        seed = c.systemd.services.systemd-boot-random-seed.environment.SYSTEMD_ESP_PATH;
        bless = c.systemd.services.systemd-bless-boot.environment.SYSTEMD_ESP_PATH;
      };
    expected = {
      device = "/dev/disk/chalk-boot/esp";
      fsType = "vfat";
      options = [
        "fmask=0177"
        "dmask=0077"
        "noexec"
        "nosuid"
        "nodev"
        "nofail"
        "x-systemd.automount"
        "x-systemd.idle-timeout=1min"
      ];
      seed = "/efi";
      bless = "/efi";
    };
  };
  # Building an image checks that it leaves room for the next: its store in a slot, its hash tree in
  # the slot's verity partition, and on the ESP the UKIs of both slots and an upgrade's; the
  # installer, never upgraded, holds one UKI.
  testImageFitCheck = {
    expr =
      let
        i = workerImages;
        summary = fits: {
          inherit (fits)
            ukis
            storeSize
            storeVeritySize
            espSize
            ;
        };
      in
      {
        image = summary i.worker-metal.fits;
        installer = summary i.installer.fits;
      };
    expected = {
      image = {
        ukis = 3;
        storeSize = "3G";
        storeVeritySize = "128M";
        espSize = "1G";
      };
      installer = {
        ukis = 1;
        storeSize = "-";
        storeVeritySize = "-";
        espSize = "260M";
      };
    };
  };
  # The UKI carries the kernel and the initrd; the store holds the modules alone. nixos-init reads
  # the bootspec in the initrd, so it is written without them.
  testStoreLeavesOutKernelAndInitrd = {
    expr =
      let
        c = w;
        forbidden =
          path: lib.any (r: builtins.match r "${path}" != null) c.system.forbiddenDependenciesRegexes;
      in
      {
        kernel = forbidden c.boot.kernelPackages.kernel;
        initrd = forbidden c.system.build.initialRamdisk;
        modules = forbidden c.system.modulesTree;
        bootspec = map (s: lib.hasInfix s c.boot.bootspec.writer) [
          "/boot.json"
          "del(.initrd) | .kernel = $kernel"
        ];
      };
    expected = {
      kernel = true;
      initrd = true;
      modules = false;
      bootspec = [
        true
        true
      ];
    };
  };
  # Images run nixos-init in place of NixOS's bash activation and link no /bin/sh or /usr/bin/env,
  # with the debug tools too, and neither the initrd nor the system path holds a shell. The build
  # refuses a shell's store path, but not bash-completion's, unless the debug tools or
  # chalkos.shell.allow let one in. The NixOS firewall, which nixpkgs's bashless profile would
  # turn off, stays on.
  testNoShell = {
    expr =
      let
        forbidden =
          c: path: lib.any (r: builtins.match "(${r}).*" path != null) c.system.forbiddenDependenciesRegexes;
        shell = c: {
          nixosInit = c.system.nixos-init.enable;
          activatable = c.system.activatable;
          binsh = c.environment.binsh;
          usrbinenv = c.environment.usrbinenv;
          initrdShell = c.boot.initrd.systemd.shell.enable;
          shutdownShell = c.systemd.shutdownRamfs.shell.enable;
          bash = lib.elem "bash-interactive" (map lib.getName c.environment.systemPackages);
          forbidden = map (forbidden c) [
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-bash-5.3p15"
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-bash-interactive-5.3p15-man"
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-busybox-1.37.0"
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-busybox-static-1.0"
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-toybox-0.8.13"
            "${builtins.storeDir}/0123456789abcdfghijklmnpqrsvwxyz-bash-completion-2.16.0"
          ];
        };
        c = worker [ ];
      in
      {
        worker = shell c;
        debug = shell (worker [ { chalkos.debug.tools = true; } ]);
        allowed = (shell (worker [ { chalkos.shell.allow = true; } ])).forbidden;
        firewall = c.networking.firewall.enable && c.networking.nftables.tables ? nixos-fw;
      };
    expected =
      let
        none = {
          nixosInit = true;
          activatable = false;
          binsh = null;
          usrbinenv = null;
          initrdShell = false;
          shutdownShell = false;
          bash = false;
          forbidden = shellsForbidden;
        };
        shellsForbidden = [
          true
          true
          true
          true
          true
          false
        ];
        noneForbidden = [
          false
          false
          false
          false
          false
          false
        ];
      in
      {
        worker = none;
        debug = none // {
          bash = true;
          forbidden = noneForbidden;
        };
        allowed = noneForbidden;
        firewall = true;
      };
  };
  # btrfs support takes a copy of btrfs-progs, which the no-shell check finds without fsck.btrfs,
  # in the system, the initrd and chalkd's path.
  testBtrfsProgs = {
    expr =
      let
        c = worker [ ];
        copy = lib.findFirst (p: lib.getName p == "btrfs-progs") null c.system.fsPackages;
      in
      {
        copied = copy != null && copy.drvPath != pkgs.btrfs-progs.drvPath;
        initrd = lib.elem copy c.boot.initrd.systemd.initrdBin;
        chalkd = lib.elem copy c.systemd.services.chalkd.path;
      };
    expected = {
      copied = true;
      initrd = true;
      chalkd = true;
    };
  };
  # The system path holds what the image's modules put there, such as the mount helpers util-linux
  # looks up there, and none of NixOS's default packages. The debug tools add a shell's tools.
  # Units name their own tools.
  testSystemPath = {
    expr =
      let
        names = c: map lib.getName c.environment.systemPackages;
        # What modules add to the system path of the worker.
        added = modules: lib.sort lib.lessThan (lib.subtractLists (names w) (names (worker modules)));
        c = w;
      in
      {
        imageAdds = added [ ({ pkgs, ... }: { environment.systemPackages = [ pkgs.hello ]; }) ];
        nixosDefaults = lib.intersectLists [
          "nano"
          "sudo"
          "openssh"
          "coreutils-full"
          "bind"
          "host"
          "perl"
          "rsync"
          "strace"
        ] (names c);
        nfs = lib.elem "nfs-utils" (names (worker [ { boot.supportedFilesystems.nfs = true; } ]));
        debug = added [ { chalkos.debug.tools = true; } ];
        # D-Bus finds systemd's services and policies through the system path.
        dbus = lib.elem c.system.path c.services.dbus.packages && lib.elem "systemd" (names c);
        locales = c.i18n.supportedLocales;
        chalkd = lib.sort lib.lessThan (map lib.getName c.systemd.services.chalkd.path);
      };
    expected = {
      imageAdds = [ "hello" ];
      nixosDefaults = [ ];
      nfs = true;
      debug = [
        "bash-interactive"
        "coreutils"
        "findutils"
        "gnugrep"
        "gnused"
        "iproute2"
        "procps"
        "util-linux"
      ];
      locales = [ "C.UTF-8/UTF-8" ];
      dbus = true;
      chalkd = [
        "btrfs-progs"
        "chalkd"
        "chrony"
        "coreutils"
        "cryptsetup"
        "dosfstools"
        "e2fsprogs"
        "efibootmgr"
        "findutils"
        "gnugrep"
        "gnused"
        "systemd"
        "systemd"
        "util-linux"
        "xfsprogs"
      ];
    };
  };

  # A diagnostic chalkd could not run fails the image's build, with a message that names its
  # option.
  testDiagnosticsRefuseWhatChalkdCannotRun =
    let
      ip = "${pkgs.iproute2}/bin/ip";
      # The messages of the failed assertions about chalkos.diagnostics of an image with d.
      refusals =
        d:
        lib.filter (lib.hasPrefix "chalkos.diagnostics.") (
          map (a: a.message) (
            lib.filter (a: !a.assertion) (worker [ { chalkos.diagnostics = d; } ]).assertions
          )
        );
      plain = {
        description = "A test.";
        role = "reader";
        command = [ ip ];
      };
      # The refusals of the diagnostic route, or in-namespace in the namespace ns-{name}, with the
      # attributes given.
      route = attrs: refusals { route = plain // attrs; };
      inNamespace =
        attrs: refusals { in-namespace = plain // { networkNamespace = "ns-{name}"; } // attrs; };
      table = {
        type = "pattern";
        regex = "^[a-z]+$";
        description = "A table.";
      };
    in
    {
      expr = {
        accepted = route {
          command = [
            ip
            "route"
            "get"
            "{address}"
          ];
          parameters.address = {
            type = "address";
            description = "An address.";
          };
        };
        name = refusals { Route_Get = plain; };
        program = route {
          command = [
            "ip"
            "route"
          ];
        };
        placeholder = route {
          command = [
            ip
            "{address}"
          ];
        };
        parameter = route { parameters.table = table; };
        parameterName = route {
          command = [
            ip
            "{Table}"
          ];
          parameters.Table = table;
        };
        optionalDefault = route {
          command = [
            ip
            "{table}"
          ];
          parameters.table = table // {
            optional = true;
            default = "main";
          };
        };
        group = route { groups = [ "chalkos-no-such-group" ]; };
        groupForm = route { groups = [ "Wheel" ]; };
        longName = refusals { ${lib.strings.replicate 65 "a"} = plain; };
        longTimeout = route { timeout = "601s"; };
        longestTimeout = route { timeout = "10m"; };
        namespace = inNamespace { parameters.name = table; };
        namespaceOptional = inNamespace {
          parameters.name = table // {
            optional = true;
          };
        };
        namespaceParameter = inNamespace { };
        # A parameter fills a namespace's name with one character at least.
        namespaceLongest = inNamespace {
          networkNamespace = "${lib.strings.replicate 254 "a"}{name}";
          parameters.name = table;
        };
        namespaceLong = inNamespace {
          networkNamespace = "${lib.strings.replicate 255 "a"}{name}";
          parameters.name = table;
        };
      };
      expected = {
        accepted = [ ];
        name = [ "chalkos.diagnostics.Route_Get: the name is not of the form [a-z][a-z0-9-]*" ];
        program = [
          "chalkos.diagnostics.route.command: its first argument, ip, is no program of the image's store"
        ];
        placeholder = [
          "chalkos.diagnostics.route: the command or networkNamespace names {address}, which is no parameter"
        ];
        parameter = [ "chalkos.diagnostics.route.parameters.table: the command names no {table}" ];
        parameterName = [
          "chalkos.diagnostics.route.parameters.Table: the command names no {Table}"
          "chalkos.diagnostics.route.parameters.Table: the name is not of the form [a-z][a-z0-9-]*"
        ];
        optionalDefault = [
          "chalkos.diagnostics.route.parameters.table: it is optional and has a default; a default fills the arguments that name it, optional drops them"
        ];
        group = [ "chalkos.diagnostics.route.groups: the image has no group chalkos-no-such-group" ];
        groupForm = [
          "chalkos.diagnostics.route.groups: Wheel is not of the form [a-z_][a-z0-9_-]*"
          "chalkos.diagnostics.route.groups: the image has no group Wheel"
        ];
        longName = [
          "chalkos.diagnostics.${lib.strings.replicate 65 "a"}: the name is longer than 64 characters"
        ];
        longTimeout = [ "chalkos.diagnostics.route.timeout: 601s is longer than 10m" ];
        longestTimeout = [ ];
        namespace = [ ];
        namespaceOptional = [
          "chalkos.diagnostics.in-namespace.parameters.name: networkNamespace names it, so it is not optional"
        ];
        namespaceParameter = [
          "chalkos.diagnostics.in-namespace: the command or networkNamespace names {name}, which is no parameter"
        ];
        namespaceLongest = [ ];
        namespaceLong = [
          "chalkos.diagnostics.in-namespace.networkNamespace: it is longer than 255 characters, each parameter counted as one"
        ];
      };
    };
  # The image writes its diagnostics to /etc/chalkos/diagnostics.json and system.build, as chalkd
  # and chalkos-rules read them, with a default and a regex as empty strings when there is none.
  testDiagnosticsReachChalkd =
    let
      c = worker [
        (
          { pkgs, ... }:
          {
            chalkos.diagnostics.mine = {
              description = "A test.";
              command = [
                "${pkgs.iproute2}/bin/ip"
                "-json"
                "route"
                "show"
                "table"
                "{table}"
              ];
              parameters.table = {
                type = "int";
                min = 1;
                max = 254;
                default = "254";
                description = "A table.";
              };
              role = "reader";
              timeout = "5s";
            };
          }
        )
      ];
      etc = etcJSON "diagnostics.json" c;
      # writeText keeps its text as an attribute, so no build runs during evaluation.
      build = builtins.fromJSON (
        builtins.unsafeDiscardStringContext c.system.build.chalkosDiagnostics.text
      );
      mine = etc.mine // {
        command = lib.tail etc.mine.command;
      };
    in
    {
      expr = {
        inherit mine;
        same = etc == build;
      };
      expected = {
        mine = {
          description = "A test.";
          command = [
            "-json"
            "route"
            "show"
            "table"
            "{table}"
          ];
          parameters.table = {
            type = "int";
            description = "A table.";
            optional = false;
            default = "254";
            min = 1;
            max = 254;
            values = [ ];
            regex = "";
          };
          role = "reader";
          timeout = "5s";
          capabilities = [ ];
          groups = [ ];
          networkNamespace = "";
        };
        same = true;
      };
    };
  # A diagnostic's network namespace is a name below /run/netns: the type refuses a slash, a space
  # and a name that starts with . or -, so no value leaves the directory.
  testDiagnosticNamespaceStaysBelowTheDirectory =
    let
      accepts =
        ns:
        (builtins.tryEval (
          builtins.unsafeDiscardStringContext
            (worker [
              (
                { pkgs, ... }:
                {
                  chalkos.diagnostics.in-namespace = {
                    description = "A test.";
                    command = [ "${pkgs.iproute2}/bin/ip" ];
                    networkNamespace = ns;
                  };
                }
              )
            ]).environment.etc."chalkos/diagnostics.json".text
        )).success;
    in
    {
      expr = map accepts [
        "inner-a.b_c"
        "_x"
        ".."
        "."
        ".x"
        "-x"
        "a/b"
        "../x"
        "a b"
        ""
      ];
      expected = [
        true
        true
        false
        false
        false
        false
        false
        false
        false
        false
      ];
    };
  # Every image declares the base diagnostics, the installer among them, each running a program of
  # the store. ip is the ip-only build, which leaves iproute2's other tools and arpd's
  # Berkeley DB out of the images.
  testBaseDiagnostics =
    let
      node = etcJSON "diagnostics.json" w;
      inInstaller = etcJSON "diagnostics.json" (installer [ ]);
      names = [
        "addresses"
        "dns-query"
        "ip-rules"
        "links"
        "neighbours"
        "nft-ruleset"
        "ping"
        "route-get"
        "routes"
        "tcp-connect"
      ];
    in
    {
      expr = {
        names = lib.attrNames node;
        installer = lib.attrNames inInstaller;
        inStore = lib.all (d: lib.hasPrefix "/nix/store/" (lib.head d.command)) (lib.attrValues node);
        ip = lib.hasSuffix "-iproute2-ip-${pkgs.iproute2.version}/bin/ip" (lib.head node.route-get.command);
        tcpConnect = {
          program = lib.hasSuffix "/bin/chalkd" (lib.head node.tcp-connect.command);
          arguments = lib.tail node.tcp-connect.command;
        };
      };
      expected = {
        inherit names;
        installer = names;
        inStore = true;
        ip = true;
        tcpConnect = {
          program = true;
          arguments = [
            "tcp-connect"
            "{address}"
            "{port}"
          ];
        };
      };
    };
  # Every image and the installer run the console on tty1 in place of the getty, with its actions;
  # an image turns the actions off, or the console with them, which brings the getty back and the
  # kernel's own console log level. chalkd and the console learn both from their units'
  # environments.
  testConsole = {
    expr =
      let
        env = c: {
          console = c.systemd.services.chalkd.environment.CHALKD_CONSOLE or null;
          actions = c.systemd.services.chalkd.environment.CHALKD_CONSOLE_ACTIONS or null;
          unit = c.systemd.services.chalkos-console.serviceConfig.TTYPath or null;
          consoleActions = c.systemd.services.chalkos-console.environment.CHALKOS_CONSOLE_ACTIONS or null;
          getty = c.systemd.services."getty@tty1".enable or true;
          autovt = c.systemd.services."autovt@tty1".enable or true;
          printk = c.boot.kernel.sysctl."kernel.printk" or null;
        };
      in
      {
        default = env w;
        installer = env (installer [ ]);
        noActions = env (worker [ { chalkos.console.actions.enable = false; } ]);
        off = env (worker [ { chalkos.console.enable = false; } ]);
      };
    expected = {
      default = {
        console = "1";
        actions = "1";
        unit = "/dev/tty1";
        consoleActions = "1";
        getty = false;
        autovt = false;
        printk = "1 4 1 7";
      };
      installer = {
        console = "1";
        actions = "1";
        unit = "/dev/tty1";
        consoleActions = "1";
        getty = false;
        autovt = false;
        printk = "1 4 1 7";
      };
      noActions = {
        console = "1";
        actions = "0";
        unit = "/dev/tty1";
        consoleActions = "0";
        getty = false;
        autovt = false;
        printk = "1 4 1 7";
      };
      off = {
        console = null;
        actions = null;
        unit = null;
        consoleActions = null;
        getty = true;
        autovt = true;
        printk = 4;
      };
    };
  };
  # No serial port or hypervisor console gets a getty: systemd's getty generator, which starts
  # them from the kernel's console= entries, is masked, and no image adds an instance itself.
  # nixpkgs's template stays, without a condition of chalkos's.
  testNoSerialGetty = {
    expr =
      let
        c = w;
      in
      {
        generator = c.systemd.generators.systemd-getty-generator;
        condition = c.systemd.services."serial-getty@".serviceConfig ? ExecCondition;
        units = lib.filter (lib.hasPrefix "serial-getty@") (lib.attrNames c.systemd.units);
      };
    expected = {
      generator = "/dev/null";
      condition = false;
      units = [ "serial-getty@.service" ];
    };
  };
  # The nftables unit runs touch, cp, rm and nft in place of nixpkgs's three bash scripts, and
  # keeps nixpkgs's ruleset, whose deletions are the file the unit saves.
  testNftablesUnitWithoutScripts = {
    expr =
      let
        s = w.systemd.services.nftables.serviceConfig;
        commands = map toString (s.ExecStart ++ [ s.ExecStartPost ] ++ s.ExecReload ++ s.ExecStop);
        # Each command's program by its name, without a store path's hash.
        programs = lib.unique (
          map (
            c: lib.last (builtins.match "([a-z0-9]{32}-)?(.*)" (baseNameOf (lib.head (lib.splitString " " c))))
          ) commands
        );
      in
      {
        inherit programs;
        rules = lib.hasSuffix "-nftables-rules" (toString (lib.elemAt s.ExecStart 1));
      };
    expected = {
      programs = [
        "touch"
        "nftables-rules"
        "cp"
        "nft"
        "rm"
      ];
      rules = true;
    };
  };
  # An image's own overlay can override chalkos's packages with overrideScope: mkImage adds the
  # chalkos scope before the image's overlays, so an image's chalkd replaces the one on the system
  # path, which is otherwise the scope's.
  testImageOverlayOverridesTheChalkosScope = {
    expr =
      let
        onPath = name: c: lib.any (p: lib.getName p == name) c.environment.systemPackages;
        custom =
          (mkImage {
            name = "custom-metal";
            platform = "metal";
            modules = [
              {
                nixpkgs.overlays = [
                  (_: prev: {
                    chalkos = prev.chalkos.overrideScope (
                      _: sp: { chalkd = sp.chalkd.overrideAttrs { pname = "chalkd-custom"; }; }
                    );
                  })
                ];
              }
            ];
          }).nixos.config;
      in
      {
        scope = lib.elem workerImages.worker-metal.nixos.pkgs.chalkos.chalkd w.environment.systemPackages;
        custom = onPath "chalkd-custom" custom;
      };
    expected = {
      scope = true;
      custom = true;
    };
  };
  # Every image loads its IPE policy: ipe in the one lsm= the kernel reads, audit for the
  # records chalkd reads, the policy text with the store's root hash filled in at build, and
  # the initrd unit that loads it before switch-root. The UKI's config names no initrd, as the
  # UKI build passes the policy's archive first and the image's initrd after it.
  testModulePolicy =
    let
      version = import ../../version.nix;
      unit = w.boot.initrd.systemd.services.chalkos-module-policy;
    in
    {
      expr = {
        lsm = lib.filter (lib.hasPrefix "lsm=") w.boot.kernelParams;
        audit = lib.elem "audit=1" w.boot.kernelParams;
        policy = w.system.build.chalkosModulePolicy;
        ukiInitrd = w.boot.uki.settings.UKI.Initrd or null;
        unit = {
          inherit (unit) wantedBy before;
          inherit (unit.unitConfig) DefaultDependencies;
          inherit (unit.serviceConfig) Type RemainAfterExit;
          load = lib.hasSuffix "/bin/chalkos-module-policy load" unit.serviceConfig.ExecStart;
        };
        stored = lib.any (
          p: lib.hasInfix "chalkos-module-policy" (toString (p.source or p))
        ) w.boot.initrd.systemd.storePaths;
      };
      expected = {
        lsm = [ "lsm=ipe,landlock,yama,bpf" ];
        audit = true;
        policy = ''
          policy_name=chalkos policy_version=${version}
          DEFAULT action=ALLOW
          DEFAULT op=KMODULE action=DENY
          op=KMODULE boot_verified=TRUE action=ALLOW
          op=KMODULE dmverity_roothash=sha256:@ROOT_HASH@ action=ALLOW
        '';
        ukiInitrd = null;
        unit = {
          wantedBy = [ "sysinit.target" ];
          before = [ "sysinit.target" ];
          DefaultDependencies = false;
          Type = "oneshot";
          RemainAfterExit = true;
          load = true;
        };
        stored = true;
      };
    };
  # An image may leave the module policy out: no ipe, no unit, nixpkgs's own UKI.
  testModulePolicyOptional =
    let
      c = worker [ { chalkos.kernel.modulePolicy.enable = false; } ];
    in
    {
      expr = {
        lsm = lib.any (lib.hasInfix "ipe") c.boot.kernelParams;
        unit = c.boot.initrd.systemd.services ? chalkos-module-policy;
        ukiInitrd = c.boot.uki.settings.UKI.Initrd != null;
      };
      expected = {
        lsm = false;
        unit = false;
        ukiInitrd = true;
      };
    };
  # The installer loads the policy too.
  testModulePolicyInstaller = {
    expr = (installer [ ]).boot.initrd.systemd.services ? chalkos-module-policy;
    expected = true;
  };
  # chalkos.usr.links puts host tools into /usr/bin and /usr/sbin of the store's file system,
  # which is /usr on a node: a link is in the store partition and referenced by the system, so the
  # store partition and the shell checks hold it. An image without links has none.
  testUsrLinks =
    let
      store = c: c.image.repart.partitions.${c.image.repart.verityStore.partitionIds.store};
      c = worker [
        (
          { pkgs, ... }:
          {
            chalkos.usr.links."bin/fstrim" = "${pkgs.util-linux}/bin/fstrim";
          }
        )
      ];
      inherit (store c) contents;
    in
    {
      expr = {
        tops = lib.attrNames contents;
        source = lib.hasInfix "chalkos-usr-links" contents."/bin".source;
        stored = lib.any (p: lib.hasInfix "chalkos-usr-links" (toString p)) c.system.extraDependencies;
        none = (store w).contents;
        usrIsStore = w.fileSystems."/nix/store".device;
      };
      expected = {
        tops = [ "/bin" ];
        source = true;
        stored = true;
        none = { };
        usrIsStore = "/usr/nix/store";
      };
    };
  # The kernel's modprobe helper, which loads the modules pods need on demand, is kmod's ELF
  # modprobe, set by nixos-init, and no modprobe.d install or remove command makes it run a shell.
  testModprobeWithoutShell =
    let
      binary = w.boot.bootspec.extensions."org.nixos.nixos-init.v1".modprobe_binary;
    in
    {
      expr = {
        modprobe = lib.hasSuffix "/bin/modprobe" binary;
        kmod = lib.hasInfix "-kmod-" binary;
        commands = builtins.match "(.*\n)?[[:space:]]*(install|remove)[[:space:]].*" w.boot.extraModprobeConfig;
      };
      expected = {
        modprobe = true;
        kmod = true;
        commands = null;
      };
    };
}
