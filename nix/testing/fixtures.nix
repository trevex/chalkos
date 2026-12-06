# The images the checks and the documentation evaluate without booting them, from one call of
# mkImages so each is evaluated once: plain, without a flavor; and examples, with the Rack and
# Hardware extensions of examples/extensions.
{ self }:
self.lib.mkImages {
  images = [
    {
      name = "plain-metal";
      platform = "metal";
    }
    {
      name = "examples-metal";
      platform = "metal";
      modules = [ ../../examples/extensions ];
    }
  ];
}
