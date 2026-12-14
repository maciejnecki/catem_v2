// The heater's commands (one per line, from USB or Bluetooth LE through
// io.c; the optical commands go to optical.c directly):
//   start stop status monitor drift reset save load clearfault export
//   profile [id|default]   set <name> <value>   cal <T>   log csv|text
//   i2cscan   pump / stat / red / blue / out (outputs.h)
//   cycle / cycle abort / hs / cfg / outs / profs (cycle.h)
// Anything else is answered with the list of commands.

#pragma once

// Runs the next waiting command line, if there is one. Called by the heater
// task once per pass.
void commands_poll(void);
