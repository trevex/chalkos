# The documentation sites of chalkos and its flavors, which share chalkos's theme: its header with
# the switcher between the sites, its logo, font, palette and stylesheet. A flavor builds its site
# with mkSite from the chalkos it pins, so it takes up a change of the theme with a new pin.
{
  # The Zensical theme directory, nix/docs/theme. mkSite places it at chalkos-theme beside the
  # site's zensical.toml, whose [project.theme] names it as custom_dir.
  theme = ../nix/docs/theme;

  # Fails when the navigation of a zensical.toml names a page that its docs_dir lacks.
  checkNav = ../nix/docs/nav.py;

  # The site of src, a directory with zensical.toml and its docs_dir, built strictly, so a broken
  # link fails the build. Zensical skips a page the navigation names but that is missing, so the
  # navigation is checked first.
  mkSite =
    {
      pkgs,
      name,
      src,
    }:
    pkgs.runCommand name
      {
        nativeBuildInputs = [
          pkgs.zensical
          pkgs.python3
        ];
      }
      ''
        export HOME=$TMPDIR
        cp -r ${src} work
        chmod -R u+w work
        cd work
        cp -r --no-preserve=mode ${../nix/docs/theme} chalkos-theme
        python3 ${../nix/docs/nav.py} zensical.toml
        zensical build --strict --clean
        cp -r site $out
      '';
}
