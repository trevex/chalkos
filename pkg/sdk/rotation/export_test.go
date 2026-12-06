package rotation

// Rotator is a fake of the rotation machinery's part that a target's rotation plays.
type Rotator = rotations

// WithFake has d run every target with r.
func WithFake(d *Driver, r Rotator) { d.fake = r }
