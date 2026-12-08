// Cycle and status lines, see cycle.h.
#include "cycle.h"

#include <stdio.h>
#include <string.h>

#include "config.h"
#include "drift.h"
#include "heater.h"
#include "io.h"
#include "optical.h"
#include "outputs.h"

// The running cycle, the heater state at the last check, and whether
// 'stop' arrived during it
static bool cycle_active;
static HeaterState cycle_previous = HeaterIdle;
static bool cycle_stopped_by_command;

// What the last @hs reported
static bool status_sent;
static HeaterState status_state;
static bool status_calibrated, status_cycle;

// What the last @cfg reported
static bool config_sent;
static float shown_setpoint, shown_rref, shown_mass_g, shown_p_real, shown_cal_offset;
static uint32_t shown_hold_s;
static uint8_t shown_profile;

// What the last @out reported
static bool outputs_sent;
static Outputs shown_outputs;

// Text for the comma-separated lines: commas would split the field.
static void no_commas(char* text) {
    for(; *text; text++)
        if(*text == ',') *text = ';';
}

static void status_print(void) {
    char fault[72];
    snprintf(fault, sizeof(fault), "%s", heater_fault_message());
    no_commas(fault);
    HeaterState state = heater_state();
    const char* run = !heater_run_active() ? "-" : (heater_run_fast() ? "fast" : "learn");
    out_printf("@hs,%s,%.3f,%.2f,%d,%d,%d,%d,%s,%lu,%lu,%lu,%s\n", heater_state_name(), heater_temperature(),
               config.setpoint, heater_sensor_ok() ? 1 : 0, fast_ready() ? 1 : 0,
               (state == HeaterWatch && fit_active()) ? 1 : 0, cycle_active ? 1 : 0, run,
               (unsigned long)heater_hold_elapsed_s(), (unsigned long)config.hold_s,
               (unsigned long)io_heater_dropped(), fault);
    status_state = state;
    status_calibrated = fast_ready();
    status_cycle = cycle_active;
    status_sent = true;
}

static void config_print(void) {
    char name[24];
    snprintf(name, sizeof(name), "%s", PROFILE_DEFS[profile_index].name);
    no_commas(name);
    out_printf("@cfg,%.2f,%.2f,%.2f,%.2f,%lu,%.3f,%u,%s\n", config.setpoint, config.rref, config.mass_g, config.p_real,
               (unsigned long)config.hold_s, config.cal_offset, (unsigned)PROFILE_DEFS[profile_index].id, name);
    shown_setpoint = config.setpoint;
    shown_rref = config.rref;
    shown_mass_g = config.mass_g;
    shown_p_real = config.p_real;
    shown_cal_offset = config.cal_offset;
    shown_hold_s = config.hold_s;
    shown_profile = profile_index;
    config_sent = true;
}

static bool config_changed(void) {
    return !config_sent || config.setpoint != shown_setpoint || config.rref != shown_rref ||
           config.mass_g != shown_mass_g || config.p_real != shown_p_real || config.cal_offset != shown_cal_offset ||
           config.hold_s != shown_hold_s || profile_index != shown_profile;
}

static void outputs_line(void) {
    shown_outputs = outputs_get();
    outputs_sent = true;
    out_printf("@out,%d,%d,%u,%u\n", shown_outputs.pump ? 1 : 0, shown_outputs.stat ? 1 : 0,
               (unsigned)shown_outputs.red, (unsigned)shown_outputs.blue);
}

static bool outputs_changed(void) {
    Outputs outputs = outputs_get();
    return !outputs_sent || outputs.pump != shown_outputs.pump || outputs.stat != shown_outputs.stat ||
           outputs.red != shown_outputs.red || outputs.blue != shown_outputs.blue;
}

static void profiles_print(void) {
    out_printf("@profiles");
    for(uint8_t index = 0; index < PROFILE_COUNT; index++) {
        char name[24];
        snprintf(name, sizeof(name), "%s", PROFILE_DEFS[index].name);
        no_commas(name);
        out_printf(",%u,%s", (unsigned)PROFILE_DEFS[index].id, name);
    }
    out_printf("\n");
}

// Ends the cycle: the optical task stops the stream, then sends @cycle,end.
static void cycle_end(const char* reason) {
    cycle_active = false;
    optical_cycle_end(reason);
}

static void cycle_start(void) {
    if(cycle_active) {
        out_printf("@err,busy,cycle\n");
        return;
    }
    if(optical_streaming()) {
        out_printf("@err,busy,cont\n");
        return;
    }
    if(!fast_ready()) {
        out_printf("@cycle,end,refused,uncalibrated\n");
        return;
    }
    if(config.hold_s == 0) {
        out_printf("@cycle,end,refused,hold0\n");
        return;
    }

    heater_start();
    if(!heater_run_active()) {
        out_printf("@cycle,end,refused,start\n");
        return;
    }

    cycle_active = true;
    cycle_stopped_by_command = false;
    cycle_previous = heater_state();
    out_printf("@cycle,start\n");
    optical_cycle_start();
}

static void cycle_abort(void) {
    if(!cycle_active) {
        out_printf("@err,nocycle\n");
        return;
    }
    cycle_stopped_by_command = true;
    heater_stop();
    cycle_end("abort");
}

// A completed hold (HOLD -> WATCH) ends the cycle and, without a loss-law
// fit, puts the heater to IDLE.
static void cycle_supervise(void) {
    HeaterState state = heater_state();
    if(!cycle_active || state == cycle_previous) return;
    HeaterState from = cycle_previous;
    cycle_previous = state;

    if(from == HeaterHold && state == HeaterWatch) {
        cycle_end("complete");
        if(!fit_active()) {
            heater_go_idle();
            cycle_previous = HeaterIdle;
            out_printf("[CYCLE] complete -- idle\n");
        }
    } else if(state == HeaterFault) {
        cycle_end("fault");
    } else if(state == HeaterIdle) {
        cycle_end(cycle_stopped_by_command ? "stop" : "refused");
    }
}

void cycle_service(void) {
    cycle_supervise();
    if(!status_sent || heater_state() != status_state || fast_ready() != status_calibrated ||
       cycle_active != status_cycle)
        status_print();
    if(config_changed()) config_print();
    if(outputs_changed()) outputs_line();
}

bool cycle_command(const char* line) {
    if(strcmp(line, "hs") == 0) {
        status_print();
        return true;
    }
    if(strcmp(line, "cfg") == 0) {
        config_print();
        return true;
    }
    if(strcmp(line, "outs") == 0) {
        outputs_line();
        return true;
    }
    if(strcmp(line, "profs") == 0) {
        profiles_print();
        return true;
    }
    if(strcmp(line, "cycle") == 0) {
        cycle_start();
        return true;
    }
    if(strcmp(line, "cycle abort") == 0) {
        cycle_abort();
        return true;
    }
    if(cycle_active && strcmp(line, "stop") == 0) cycle_stopped_by_command = true;
    return false;
}
