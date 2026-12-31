package job

// FusionSteering exposes the turn's input mailbox to the fusion wait: a
// steer the room accepted is attributed to this exact turn — the one
// running now — never to a sibling turn still queued behind it. It is the
// same mailbox SteerInput delivers into, so an accepted input and the
// wait that releases on it always name the same turn.
func (j *Send) FusionSteering() *SteeringInput { return j.mailbox() }

// FusionSteering is Send's, for the regenerated turn an edit runs.
func (j *Edit) FusionSteering() *SteeringInput { return j.mailbox() }

// FusionSteering is Send's, for the turn a resume continues.
func (j *Resume) FusionSteering() *SteeringInput { return j.mailbox() }
