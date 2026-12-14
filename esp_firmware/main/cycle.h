// The cycle (one whole heat-and-hold test with the optical stream recorded
// over the same span) and the GUI's machine-readable status lines.
//
//   cycle        a calibrated board only: runs the heater 'start' and starts
//                the optical stream together. When the hold completes the
//                stream stops at the same moment, '@cycle,end,complete' is
//                sent and the board goes to IDLE (after a learning run it
//                stays in WATCH for the loss-law fit; a cycle never starts
//                one, as it needs a calibrated board).
//                Refused: @err,busy,cycle (a cycle runs), @err,busy,cont
//                (the stream runs), @cycle,end,refused,uncalibrated (no
//                model: calibrate with 'start' first), @cycle,end,refused,
//                hold0 (hold_s 0 holds forever), @cycle,end,refused,start
//                (the heater refused 'start'; its reason is printed above).
//   cycle abort  heater 'stop', stream stopped, '@cycle,end,abort'
//                (@err,nocycle if none runs)
//   hs           -> @hs,<state>,<T>,<setpoint>,<sensor_ok>,<calibrated>,
//                   <fitting>,<cycle>,<run fast|learn|->,<hold_elapsed_s>,
//                   <hold_s>,<text_dropped>,<fault>
//                also sent by itself when the state, 'calibrated' or the
//                cycle changes
//   cfg          -> @cfg,<setpoint>,<rref>,<mass_g>,<p_real>,<hold_s>,
//                   <cal_offset>,<profile id>,<profile name>
//                also sent by itself when one of these values changes
//   outs         -> @out,<pump 0/1>,<stat 0/1>,<red %>,<blue %>
//                also sent by itself when an output changes
//   profs        -> @profiles,<id>,<name>,<id>,<name>,... (all profiles,
//                compiled order; the active one is in @cfg)
//
// A cycle also ends with '@cycle,end,<reason>':
//   fault    the heater went to FAULT
//   stop     'stop' ended the run
//   refused  the run ended before it started (PRESTART: start refused)
// The optical task sends @cycle,end after its last sample line.

#pragma once

#include <stdbool.h>

// Runs cycle / cycle abort / hs / cfg / outs / profs; false if the line is
// not one of these. A 'stop' during a cycle is noted (for the end reason)
// and left to the heater (false).
bool cycle_command(const char* line);

// After every heater pass: ends a cycle whose heater run ended, then sends
// @hs, @cfg and @out where they changed.
void cycle_service(void);
