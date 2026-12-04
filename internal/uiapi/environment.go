package uiapi

const NativeIOSEngine = "sinapis-ios"

func (c Check) Clone() Check {
	c.Engines = append([]string(nil), c.Engines...)
	if c.Repair != nil {
		repair := *c.Repair
		repair.Steps = append([]string(nil), repair.Steps...)
		repair.Commands = append([]string(nil), repair.Commands...)
		if repair.Action != nil {
			action := *repair.Action
			repair.Action = &action
		}
		c.Repair = &repair
	}
	return c
}

// Clone transfers a report without sharing mutable check metadata or repair
// instructions between a daemon publisher and a window-owned snapshot.
func (e Environment) Clone() Environment {
	e.Engines = append([]string(nil), e.Engines...)
	e.Checks = append([]Check(nil), e.Checks...)
	for index := range e.Checks {
		e.Checks[index] = e.Checks[index].Clone()
	}
	return e
}
