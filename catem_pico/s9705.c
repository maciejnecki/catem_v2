// S9705 edge counter, see s9705.h.
#include "s9705.h"

#include "hardware/irq.h"
#include "hardware/pwm.h"
#include "hardware/sync.h"
#include "pico/stdlib.h"

// The counter wraps from this back to 0, raising the wrap interrupt
#define COUNTER_TOP 0xFFFF

static uint slice;

// Counter wraps since the last clear, the upper 16 bits of the total
static volatile uint32_t wraps;

// Adds one wrap to the running total.
static void on_wrap(void) {
    pwm_clear_irq(slice);
    wraps++;
}

void s9705_init(void) {
    slice = pwm_gpio_to_slice_num(S9705_PIN);

    // The slice counts rising edges on its B pin, divided by 1
    pwm_config config = pwm_get_default_config();
    pwm_config_set_clkdiv_mode(&config, PWM_DIV_B_RISING);
    pwm_config_set_clkdiv_int(&config, 1);
    pwm_config_set_wrap(&config, COUNTER_TOP);
    pwm_init(slice, &config, false);

    // A pull-down makes an absent or disabled S9705 (output high impedance)
    // read a steady 0 Hz
    gpio_set_function(S9705_PIN, GPIO_FUNC_PWM);
    gpio_pull_down(S9705_PIN);

    // The wrap interrupt carries the count past 16 bits
    pwm_clear_irq(slice);
    pwm_set_irq_enabled(slice, true);
    irq_set_exclusive_handler(PWM_DEFAULT_IRQ_NUM(), on_wrap);
    irq_set_enabled(PWM_DEFAULT_IRQ_NUM(), true);

    s9705_clear();
    pwm_set_enabled(slice, true);
}

void s9705_clear(void) {
    uint32_t saved = save_and_disable_interrupts();
    pwm_set_counter(slice, 0);
    pwm_clear_irq(slice);
    wraps = 0;
    restore_interrupts(saved);
}

// Reads the counter and its wraps with interrupts off, so they belong
// together. A wrap whose interrupt is still pending is not yet in wraps; it
// is added if the counter was read after it (a low reading), and not if the
// counter was read just before it (a high reading).
uint32_t s9705_count(void) {
    uint32_t saved = save_and_disable_interrupts();
    uint32_t low = pwm_get_counter(slice);
    uint32_t high = wraps;
    bool wrap_pending = pwm_get_irq_status_mask() & (1u << slice);
    restore_interrupts(saved);
    if(wrap_pending && low < (COUNTER_TOP + 1) / 2) high++;
    return (high << 16) | low;
}
