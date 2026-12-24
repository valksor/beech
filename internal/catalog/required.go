package catalog

// required confines the program of each package, and of no package, when the host of the session requires it.
func (v View) required(pkg Package) Package {
	if v.Session.Maximum != nil {
		pkg.Confined, pkg.Maximum = true, v.Session.Maximum
	}
	return pkg
}
