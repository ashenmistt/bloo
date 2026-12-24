#import <Cocoa/Cocoa.h>

double bloo_key_repeat_delay(void) { return [NSEvent keyRepeatDelay]; }
double bloo_key_repeat_interval(void) { return [NSEvent keyRepeatInterval]; }
