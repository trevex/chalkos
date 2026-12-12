# The images the checks and the documentation evaluate without booting them, from one call of
# mkImages so each is evaluated once: plain, without a flavor, on metal and as a container; and
# examples, with the Rack and Hardware extensions of examples/extensions.
{ self }:
self.lib.mkImages {
  images = [
    {
      name = "plain-metal";
      platform = "metal";
    }
    {
      name = "plain-container";
      platform = "container";
    }
    {
      name = "examples-metal";
      platform = "metal";
      modules = [ ../../examples/extensions ];
    }
  ];
}
