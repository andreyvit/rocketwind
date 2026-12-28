// Package rocketwind compiles Tailwind CSS in pure Go with no external
// dependencies. It targets Tailwind CSS 4.3.4 and supports 3.4.17 through
// the [Tailwind3] compatibility profile.
//
// Use [New] to generate utilities with the default theme or [Compile] to
// start from a stylesheet. Call [Compiler.Build] with complete class names.
// [Compiler.KnownCandidates] filters names to those that generate rules.
// [Optimize] prepares the resulting CSS for browsers.
//
// [Filesystem.LoadStylesheet] and [Filesystem.LoadModule] resolve imports,
// configuration and plugins. [Filesystem.Scan] finds classes in the same
// filesystem using the stylesheet's source rules. For incremental builds,
// keep a [Scanner] to track source changes and a [Builder] to accumulate classes.
//
// For configurable components, use [Compiler.Prepare] to parse a class list
// once and [Compiler.Render] to generate named rules with different values.
//
// A [Compiler] or [Template] can be shared across goroutines. Each [Builder],
// [Scanner] and [Canonicalizer] belongs to one caller.
package rocketwind
