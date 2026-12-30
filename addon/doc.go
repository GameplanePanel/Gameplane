// Package addon is the shared contract between the Gameplane add-on charts
// and the parts that read what is installed (spec 058).
//
// Each add-on chart renders one ConfigMap, its presence record, in the
// control-plane namespace. The API and the operator read those records
// instead of start-up flags, so installing or removing an add-on takes effect
// without a restart of the main install.
//
// The package uses the standard library only.
package addon
