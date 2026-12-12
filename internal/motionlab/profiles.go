package motionlab

// Each advertised profile must have its own detector, equipment and rig mapping
// in the worker. Unsupported catalog entries remain ordinary FitLog exercises.
type exerciseProfile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Rig     string `json:"rig_id"`
}

var profiles = []exerciseProfile{
	{ID: "lat_pulldown_wide", Name: "Тяга верхнего блока к груди широким хватом", Version: "pulldown-projected-v1", Rig: "kinetic-pulldown-v1"},
}

func lookupProfile(id string) (exerciseProfile, bool) {
	for _, p := range profiles {
		if p.ID == id {
			return p, true
		}
	}
	return exerciseProfile{}, false
}
