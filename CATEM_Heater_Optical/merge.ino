/* ===========================================================================
 * merge.ino -- the heater's side of CATEM_Heater_Optical (MERGE)
 *
 * Commands added to the heater's set (handled before the heater's own):
 *   cycle        a calibrated board only: runs the heater 'start' and starts
 *                the optical stream together. When the hold completes the
 *                stream stops at the same moment, '@cycle,end,complete' is
 *                sent and the board goes to IDLE (after a learning run it
 *                stays in WATCH for the loss-law fit; a cycle never starts
 *                one, as it needs a calibrated board).
 *                Refused: @err,busy,cycle (a cycle runs), @err,busy,cont
 *                (the stream runs), @cycle,end,refused,uncalibrated (no
 *                model: calibrate with 'start' first), @cycle,end,refused,
 *                hold0 (hold_s 0 holds forever), @cycle,end,refused,start
 *                (the heater refused 'start'; its reason is printed above).
 *   cycle abort  heater 'stop', stream stopped, '@cycle,end,abort'
 *                (@err,nocycle if none runs)
 *   hs           -> @hs,<state>,<T>,<setpoint>,<sensor_ok>,<calibrated>,
 *                   <fitting>,<cycle>,<run fast|learn|->,<hold_elapsed_s>,
 *                   <hold_s>,<text_dropped>,<fault>
 *                also sent by itself when the state, 'calibrated' or the
 *                cycle changes
 *   cfg          -> @cfg,<setpoint>,<rref>,<mass_g>,<p_real>,<hold_s>,
 *                   <cal_offset>,<profile id>,<profile name>
 *                also sent by itself when one of these values changes
 *   outs         -> @out,<pump 0/1>,<stat 0/1>,<red %>,<blue %>
 *                also sent by itself when an output changes (pump, stat,
 *                red, blue commands)
 *   profs        -> @profiles,<id>,<name>,<id>,<name>,... (all profiles,
 *                compiled order; the active one is in @cfg)
 *
 * A cycle also ends with '@cycle,end,<reason>':
 *   fault    the heater went to FAULT
 *   stop     'stop' ended the run
 *   refused  the run ended before it started (PRESTART: start refused)
 * The optical task sends @cycle,end after its last sample line.
 * ======================================================================== */

/* Running cycle */
bool  cycle_active     = false;
State cycle_prev       = IDLE;    // heater state at the last check
bool  cycle_by_command = false;   // 'stop' arrived during the cycle

/* What the last @hs and @cfg reported */
State hs_state         = FAULT;
bool  hs_calibrated    = false;
bool  hs_cycle         = false;
bool  hs_sent          = false;

struct CfgShown {
  float setpoint, rref, mass_g, p_real, cal_offset;
  uint32_t hold_s;
  uint8_t prof;
};
CfgShown cfg_shown;
bool     cfg_sent = false;

/* What the last @out reported */
bool    outs_sent = false, outs_pump = false, outs_stat = false;
uint8_t outs_red = 0, outs_blue = 0;

/* Text for the comma-separated lines: commas would split the field. */
void noCommas(char *text) {
  for (; *text; text++) if (*text == ',') *text = ';';
}

bool runActive() {
  return state == PULSE || state == SETTLE || state == HOLD || state == PRESTART;
}

void hsPrint() {
  char fault[sizeof(fault_msg)];
  snprintf(fault, sizeof(fault), "%s", state == FAULT ? fault_msg : "");
  noCommas(fault);
  uint32_t hold_el = (state == HOLD) ? (millis() - hold_began_ms) / 1000 : 0;
  const char *run = !runActive() ? "-" : (run_fast ? "fast" : "learn");
  Out.printf("@hs,%s,%.3f,%.2f,%d,%d,%d,%d,%s,%lu,%lu,%lu,%s\n",
             STATE_NAME[state], t_now, cfg.setpoint, sensor_ok ? 1 : 0,
             fastReady() ? 1 : 0, (state == WATCH && wfit_active) ? 1 : 0,
             cycle_active ? 1 : 0, run, (unsigned long)hold_el, (unsigned long)cfg.hold_s,
             (unsigned long)io_heater_dropped(), fault);
  hs_state      = state;
  hs_calibrated = fastReady();
  hs_cycle      = cycle_active;
  hs_sent       = true;
}

void hsOnChange() {
  if (!hs_sent || state != hs_state || fastReady() != hs_calibrated || cycle_active != hs_cycle)
    hsPrint();
}

/* (No function takes or returns CfgShown: the Arduino builder puts its
   generated prototypes above the struct.) */
void cfgRemember() {
  cfg_shown.setpoint   = cfg.setpoint;
  cfg_shown.rref       = cfg.rref;
  cfg_shown.mass_g     = cfg.mass_g;
  cfg_shown.p_real     = cfg.p_real;
  cfg_shown.cal_offset = cfg.cal_offset;
  cfg_shown.hold_s     = cfg.hold_s;
  cfg_shown.prof       = prof_idx;
  cfg_sent             = true;
}

bool cfgChanged() {
  return !cfg_sent || cfg.setpoint != cfg_shown.setpoint || cfg.rref != cfg_shown.rref ||
         cfg.mass_g != cfg_shown.mass_g || cfg.p_real != cfg_shown.p_real ||
         cfg.cal_offset != cfg_shown.cal_offset || cfg.hold_s != cfg_shown.hold_s ||
         prof_idx != cfg_shown.prof;
}

void cfgPrint() {
  char name[24];
  snprintf(name, sizeof(name), "%s", PROFILE_DEFS[prof_idx].name);
  noCommas(name);
  Out.printf("@cfg,%.2f,%.2f,%.2f,%.2f,%lu,%.3f,%u,%s\n",
             cfg.setpoint, cfg.rref, cfg.mass_g, cfg.p_real, (unsigned long)cfg.hold_s,
             cfg.cal_offset, (unsigned)PROFILE_DEFS[prof_idx].id, name);
  cfgRemember();
}

void cfgOnChange() {
  if (cfgChanged()) cfgPrint();
}

void outsPrint() {
  outs_pump = out_pump; outs_stat = out_stat; outs_red = out_red; outs_blue = out_blue;
  outs_sent = true;
  Out.printf("@out,%d,%d,%u,%u\n", out_pump ? 1 : 0, out_stat ? 1 : 0,
             (unsigned)out_red, (unsigned)out_blue);
}

void outsOnChange() {
  if (!outs_sent || out_pump != outs_pump || out_stat != outs_stat ||
      out_red != outs_red || out_blue != outs_blue) outsPrint();
}

void profilesPrint() {
  Out.print("@profiles");
  for (uint8_t i = 0; i < PROFILE_N; i++) {
    char name[24];
    snprintf(name, sizeof(name), "%s", PROFILE_DEFS[i].name);
    noCommas(name);
    Out.printf(",%u,%s", (unsigned)PROFILE_DEFS[i].id, name);
  }
  Out.print("\n");
}

/* Ends the cycle: the optical task stops the stream, then sends @cycle,end. */
void cycleEnd(const char *reason) {
  cycle_active = false;
  optical_cycle_end(reason);
}

void cycleStart() {
  if (cycle_active)        { Out.println("@err,busy,cycle"); return; }
  if (optical_streaming()) { Out.println("@err,busy,cont");  return; }
  if (!fastReady())        { Out.println("@cycle,end,refused,uncalibrated"); return; }
  if (cfg.hold_s == 0)     { Out.println("@cycle,end,refused,hold0"); return; }

  heaterCommand("start");
  if (!runActive())        { Out.println("@cycle,end,refused,start"); return; }

  cycle_active     = true;
  cycle_by_command = false;
  cycle_prev       = state;
  Out.println("@cycle,start");
  optical_cycle_start();
}

void cycleAbort() {
  if (!cycle_active) { Out.println("@err,nocycle"); return; }
  heaterCommand("stop");
  cycleEnd("abort");
}

/* Called every loop() pass, after the state machine. */
void cycleSupervise() {
  if (!cycle_active || state == cycle_prev) return;
  State from = cycle_prev;
  cycle_prev = state;

  if (from == HOLD && state == WATCH) {        // the hold completed
    cycleEnd("complete");
    if (!wfit_active) {
      gateOff();
      state      = IDLE;
      cycle_prev = IDLE;
      Out.println("[CYCLE] complete -- idle");
    }
  }
  else if (state == FAULT) cycleEnd("fault");
  else if (state == IDLE)  cycleEnd(cycle_by_command ? "stop" : "refused");
}

/* The commands added by the merge; false: not one of them. 'stop' is only
 * noted (for the end reason) and left to the heater. */
bool mergeCommand(const String &line) {
  if (line == "hs")          { hsPrint();    return true; }
  if (line == "cfg")         { cfgPrint();   return true; }
  if (line == "outs")        { outsPrint();  return true; }
  if (line == "profs")       { profilesPrint(); return true; }
  if (line == "cycle")       { cycleStart(); return true; }
  if (line == "cycle abort") { cycleAbort(); return true; }
  if (cycle_active && line == "stop")
    cycle_by_command = true;
  return false;
}
