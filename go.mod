module github.com/akira-toriyama/quern

// Floor is a supported minor (never an EOL pin); `toolchain` names the build
// toolchain. CI leaves GOTOOLCHAIN unset so setup-go reads this file, honors the
// `toolchain` line and pins it; a job-level GOTOOLCHAIN=local up front would make
// setup-go skip the toolchain line and install the bare floor instead.
go 1.27

toolchain go1.27.5
