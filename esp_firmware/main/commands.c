// Heater commands, see commands.h.
#include "commands.h"

#include <stdlib.h>
#include <string.h>

#include "config.h"
#include "cycle.h"
#include "drift.h"
#include "heater.h"
#include "io.h"
#include "max31865.h"
#include "outputs.h"
#include "pressure.h"

// Lower limit on the user-settable fast reserve, K
#define FAST_RESERVE_MIN 0.3f

// Accepted range of p_real, W
#define P_REAL_MIN 1.0f
#define P_REAL_MAX 200.0f

// How many readings 'drift' prints
#define DRIFT_REPORT_NEWEST 30

// 'set <name> <value>': sets one parameter and prints it. mass_g and p_real
// discard the learned model, because they define the safety bound.
static void set_parameter(const char* name, float value) {
    if(strcmp(name, "rref") == 0) {
        config.rref = value;
    } else if(strcmp(name, "rnom") == 0) {
        config.rnom = value;
    } else if(strcmp(name, "cal_offset") == 0) {
        config.cal_offset = value;
    } else if(strcmp(name, "mass_g") == 0) {
        config.mass_g = value;
        k_invalidate("mass_g changed");
    } else if(strcmp(name, "p_real") == 0) {
        if(value < P_REAL_MIN || value > P_REAL_MAX) {
            out_printf("[CMD] p_real must be 1..200 W\n");
            return;
        }
        config.p_real = value;
        k_invalidate("p_real changed");
    } else if(strcmp(name, "p_heater") == 0) {
        out_printf("[CMD] p_heater was replaced by p_real: enter the MEASURED power,\n");
        out_printf("      the firmware adds its own safety margin\n");
        return;
    } else if(strcmp(name, "setpoint") == 0) {
        // k survives: it does not depend on the setpoint
        config.setpoint = value;
    } else if(strcmp(name, "tol") == 0) {
        config.tol = value;
    } else if(strcmp(name, "margin") == 0) {
        config.margin = value;
    } else if(strcmp(name, "k_maxgrow") == 0) {
        config.k_maxgrow = value;
    } else if(strcmp(name, "hold_s") == 0) {
        config.hold_s = (uint32_t)value;
    } else if(strcmp(name, "fast_reserve") == 0) {
        if(value < FAST_RESERVE_MIN) {
            out_printf("[CMD] fast_reserve must be >= %.1f K\n", FAST_RESERVE_MIN);
            return;
        }
        config.fast_reserve = value;
    } else if(strcmp(name, "fast") == 0) {
        config.fast_enable = value != 0;
    } else if(strcmp(name, "filt50") == 0) {
        config.filt50 = value != 0;
        max31865_enable_50hz(config.filt50);
    } else if(strcmp(name, "press_k") == 0) {
        // Stored at once, no 'save' needed
        if(!pressure_set_k(value)) return;
    } else if(strcmp(name, "press_span") == 0) {
        if(!pressure_set_span(value)) return;
    } else {
        out_printf("[CMD] unknown parameter\n");
        return;
    }
    out_printf("[CFG] %s = %.4f\n", name, value);
}

// "set <name> <value>": the name runs from the first space to the second.
static void set_command(const char* line) {
    const char* first_space = strchr(line, ' ');
    const char* second_space = first_space ? strchr(first_space + 1, ' ') : NULL;
    if(!second_space) {
        out_printf("[CMD] usage: set <name> <value>\n");
        return;
    }
    char name[IO_LINE_BYTES];
    size_t length = (size_t)(second_space - first_space - 1);
    memcpy(name, first_space + 1, length);
    name[length] = 0;
    set_parameter(name, (float)atof(second_space + 1));
}

// "profile <id>": the argument without surrounding spaces.
static void profile_command(const char* argument) {
    char trimmed[IO_LINE_BYTES];
    while(*argument == ' ' || *argument == '\t')
        argument++;
    size_t length = strlen(argument);
    while(length > 0 && (argument[length - 1] == ' ' || argument[length - 1] == '\t'))
        length--;
    memcpy(trimmed, argument, length);
    trimmed[length] = 0;
    heater_select_profile(trimmed);
}

static bool starts_with(const char* line, const char* prefix) {
    return strncmp(line, prefix, strlen(prefix)) == 0;
}

// The cycle's commands first (they run 'start' and 'stop' themselves), then
// the heater's own.
static void run_command(const char* line) {
    if(line[0] == 0) return;
    if(cycle_command(line)) return;

    if(strcmp(line, "stop") == 0) {
        heater_stop();
    } else if(strcmp(line, "start") == 0) {
        heater_start();
    } else if(strcmp(line, "status") == 0) {
        heater_status();
    } else if(strcmp(line, "drift") == 0) {
        drift_report(DRIFT_REPORT_NEWEST);
    } else if(strcmp(line, "save") == 0) {
        config_save();
    } else if(strcmp(line, "load") == 0) {
        config_load();
    } else if(strcmp(line, "reset") == 0) {
        heater_reset_model();
    } else if(strcmp(line, "export") == 0) {
        profile_export();
    } else if(strcmp(line, "profile") == 0 || strcmp(line, "profiles") == 0) {
        profile_list();
    } else if(starts_with(line, "profile ")) {
        profile_command(line + strlen("profile "));
    } else if(strcmp(line, "clearfault") == 0) {
        heater_clear_fault();
    } else if(strcmp(line, "i2cscan") == 0 || strcmp(line, "i2c") == 0) {
        pressure_i2c_scan();
    } else if(strcmp(line, "monitor") == 0) {
        heater_monitor();
    } else if(strcmp(line, "log csv") == 0) {
        heater_log_csv(true);
    } else if(strcmp(line, "log text") == 0) {
        heater_log_csv(false);
    } else if(starts_with(line, "cal ")) {
        heater_calibrate((float)atof(line + strlen("cal ")));
    } else if(starts_with(line, "set ")) {
        set_command(line);
    } else if(!outputs_command(line)) {
        out_printf("[CMD] start stop status monitor reset save load clearfault "
                   "profile [id|default] export set <n> <v> | cal <T> | log csv|text\n"
                   "      i2cscan  pump [on|off]  stat [on|off]  red|blue [on|off|0-100]  out\n");
    }
}

void commands_poll(void) {
    char line[IO_LINE_BYTES];
    if(io_take_heater_line(line)) run_command(line);
}
