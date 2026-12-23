// Package glsl is the front end for WebGL's shading languages, GLSL ES 1.00
// and 3.00: it preprocesses, parses and checks shaders (Compile) and links
// them to programs (Link), with the errors GL reports.
//
// The result is a typed syntax tree with every overload, constant and
// implicit rule resolved. The drivers of package webgl make their code from
// it: webgl/soft its vector programs, a GPU driver the source of its API's
// language.
package glsl
