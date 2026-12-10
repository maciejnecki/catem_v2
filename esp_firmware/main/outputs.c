// Manual outputs, see outputs.h.
#include "outputs.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "board.h"
#include "driver/gpio.h"
#include "driver/ledc.h"
#include "io.h"

// LED PWM: 1 kHz, 8 bits; a duty of 2^8 is steady on
#define LED_PWM_HZ    1000
#define LED_PWM_BITS  LEDC_TIMER_8_BIT
#define LED_DUTY_MAX  255
#define LED_DUTY_FULL 256
#define LED_TIMER     LEDC_TIMER_0
#define LED_MODE      LEDC_LOW_SPEED_MODE
#define CHANNEL_RED   LEDC_CHANNEL_0
#define CHANNEL_BLUE  LEDC_CHANNEL_1

// Command word and argument: as long as a whole command line, so nothing is
// cut off
#define WORD_BYTES IO_LINE_BYTES

static Outputs current;

// Brightness that 'on' and a toggle return to
static uint8_t red_last = 100, blue_last = 100;

// Sets an LED channel to a brightness in %: duty = pct * 255 / 100, and the
// full-scale duty is raised to steady on.
static void led_write_percent(ledc_channel_t channel, uint8_t percent) {
    uint32_t duty = (uint32_t)percent * LED_DUTY_MAX / 100;
    if(duty >= LED_DUTY_MAX) duty = LED_DUTY_FULL;
    ledc_set_duty(LED_MODE, channel, duty);
    ledc_update_duty(LED_MODE, channel);
}

// One LED channel on its pin, off.
static void led_attach(ledc_channel_t channel, int pin) {
    ledc_channel_config_t config = {
        .gpio_num = pin,
        .speed_mode = LED_MODE,
        .channel = channel,
        .timer_sel = LED_TIMER,
        .duty = 0,
        .hpoint = 0,
    };
    ledc_channel_config(&config);
}

void outputs_begin(void) {
    gpio_set_level(PIN_PUMP, 0);
    gpio_set_level(PIN_STAT, 0);
    gpio_config_t plain = {
        .pin_bit_mask = (1ULL << PIN_PUMP) | (1ULL << PIN_STAT),
        .mode = GPIO_MODE_OUTPUT,
        .pull_up_en = GPIO_PULLUP_DISABLE,
        .pull_down_en = GPIO_PULLDOWN_DISABLE,
        .intr_type = GPIO_INTR_DISABLE,
    };
    gpio_config(&plain);
    gpio_set_level(PIN_PUMP, 0);
    gpio_set_level(PIN_STAT, 0);

    ledc_timer_config_t timer = {
        .speed_mode = LED_MODE,
        .duty_resolution = LED_PWM_BITS,
        .timer_num = LED_TIMER,
        .freq_hz = LED_PWM_HZ,
        .clk_cfg = LEDC_AUTO_CLK,
    };
    ledc_timer_config(&timer);
    led_attach(CHANNEL_RED, PIN_LED_RED);
    led_attach(CHANNEL_BLUE, PIN_LED_BLUE);
    led_write_percent(CHANNEL_RED, 0);
    led_write_percent(CHANNEL_BLUE, 0);
    current = (Outputs){0};
}

Outputs outputs_get(void) {
    return current;
}

void outputs_print(void) {
    out_printf("[OUT] pump %s   stat %s   red %u %%   blue %u %%\n", current.pump ? "ON" : "off",
               current.stat ? "ON" : "off", (unsigned)current.red, (unsigned)current.blue);
}

static void pump_set(bool on) {
    current.pump = on;
    gpio_set_level(PIN_PUMP, on ? 1 : 0);
}

static void stat_set(bool on) {
    current.stat = on;
    gpio_set_level(PIN_STAT, on ? 1 : 0);
}

// Sets red or blue; switching one on switches the other off.
static void led_set(bool red, uint8_t percent) {
    if(percent > 100) percent = 100;
    if(red) {
        current.red = percent;
        if(percent) red_last = percent;
        led_write_percent(CHANNEL_RED, percent);
    } else {
        current.blue = percent;
        if(percent) blue_last = percent;
        led_write_percent(CHANNEL_BLUE, percent);
    }
    if(percent > 0 && (red ? current.blue : current.red) > 0) {
        if(red) {
            current.blue = 0;
            led_write_percent(CHANNEL_BLUE, 0);
        } else {
            current.red = 0;
            led_write_percent(CHANNEL_RED, 0);
        }
        out_printf("[OUT] %s switched off (red and blue are never on together)\n", red ? "blue" : "red");
    }
}

// "", "on", "off", "1", "0" -> 1 on, 0 off, 2 toggle, -1 unknown.
static int parse_switch(const char* argument) {
    if(argument[0] == 0) return 2;
    if(strcmp(argument, "on") == 0 || strcmp(argument, "1") == 0) return 1;
    if(strcmp(argument, "off") == 0 || strcmp(argument, "0") == 0) return 0;
    return -1;
}

// Splits "word argument" into the word and the argument, trimmed and in
// lower case.
static void split(const char* line, char* word, char* argument) {
    const char* space = strchr(line, ' ');
    size_t word_length = space ? (size_t)(space - line) : strlen(line);
    if(word_length >= WORD_BYTES) word_length = WORD_BYTES - 1;
    memcpy(word, line, word_length);
    word[word_length] = 0;

    const char* rest = space ? space + 1 : "";
    while(*rest == ' ' || *rest == '\t')
        rest++;
    size_t length = 0;
    while(rest[length] && length < WORD_BYTES - 1) {
        argument[length] = (char)tolower((unsigned char)rest[length]);
        length++;
    }
    while(length > 0 && (argument[length - 1] == ' ' || argument[length - 1] == '\t'))
        length--;
    argument[length] = 0;
}

bool outputs_command(const char* line) {
    char word[WORD_BYTES], argument[WORD_BYTES];
    split(line, word, argument);

    if(strcmp(word, "out") == 0 || strcmp(word, "outputs") == 0) {
        outputs_print();
        return true;
    }

    // pump / stat: on, off or toggle
    if(strcmp(word, "pump") == 0 || strcmp(word, "stat") == 0) {
        bool pump = strcmp(word, "pump") == 0;
        int value = parse_switch(argument);
        if(value < 0) {
            out_printf("[CMD] usage: %s [on|off]\n", word);
            return true;
        }
        bool was_on = pump ? current.pump : current.stat;
        bool on = value == 2 ? !was_on : value == 1;
        if(pump)
            pump_set(on);
        else
            stat_set(on);
        outputs_print();
        return true;
    }

    // red / blue: on (last brightness), off, toggle or a brightness 0-100
    if(strcmp(word, "red") == 0 || strcmp(word, "blue") == 0) {
        bool red = strcmp(word, "red") == 0;
        uint8_t now = red ? current.red : current.blue;
        uint8_t last = red ? red_last : blue_last;
        int value = parse_switch(argument);
        int percent;
        if(value == 2) {
            percent = now ? 0 : last;
        } else if(value == 1) {
            percent = last;
        } else if(value == 0) {
            percent = 0;
        } else {
            char* end;
            long number = strtol(argument, &end, 10);
            if(*end != 0 || number < 0 || number > 100) {
                out_printf("[CMD] usage: %s [on|off|0-100]\n", word);
                return true;
            }
            percent = (int)number;
        }
        led_set(red, (uint8_t)percent);
        outputs_print();
        return true;
    }
    return false;
}
