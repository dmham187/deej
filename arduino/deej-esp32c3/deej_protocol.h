// Parsing of the lines the PC sends to the controller (docs/adr/0012-firmware-konfiguration-ueber-gui.md).
//
// This file is pure C++ without any Arduino dependency on purpose: the logic that decides what a line means
// is small, easy to review and can be tested on the PC (arduino/tests/protocol_test.cpp).
//
// Lines from the PC:
//   ?caps                          ask what the firmware can do
//   !set|pins|<gpio>,<gpio>,...    stage the slider pins (slider 0 first), applied by "!apply"
//   !apply                         apply what was staged
//   !defaults                      back to the built-in pins (staged and applied at once)
// Everything else is ignored without any effect.

#ifndef DEEJ_PROTOCOL_H
#define DEEJ_PROTOCOL_H

#include <stddef.h>
#include <string.h>

// longest accepted line, without the line ending. Longer lines are dropped completely
#define PROTOCOL_MAX_LINE 64

// version of the settings protocol, reported by "?caps"
#define PROTOCOL_VERSION 1

// A line is collected byte by byte. feed() never blocks and never writes outside of its buffer
class LineReader {
 public:
  // Takes the next byte. Returns true when a complete, valid line is ready: then line() holds it as a
  // C string without line ending. A line is dropped (false) if it is empty, longer than
  // PROTOCOL_MAX_LINE, or contains anything but printable ASCII ('\r' is skipped, so CRLF and LF both work)
  bool feed(char c) {
    if (done_) {
      reset();
    }

    if (c == '\n') {
      bool ok = !bad_ && length_ > 0;
      buffer_[length_] = '\0';
      done_ = ok;

      if (!ok) {
        reset();
      }

      return ok;
    }

    if (c == '\r') {
      return false;
    }

    if (c < 0x20 || c > 0x7e) {
      bad_ = true;
      return false;
    }

    if (length_ >= PROTOCOL_MAX_LINE) {
      bad_ = true;  // too long: keep skipping until the line ends
      return false;
    }

    buffer_[length_++] = c;

    return false;
  }

  const char* line() const { return buffer_; }

 private:
  void reset() {
    length_ = 0;
    bad_ = false;
    done_ = false;
    buffer_[0] = '\0';
  }

  char buffer_[PROTOCOL_MAX_LINE + 1] = {0};
  size_t length_ = 0;
  bool bad_ = false;
  bool done_ = false;
};

// Parses a comma separated list of GPIO numbers ("0,1,2,4") into pins/count.
// Valid if: 1..maxCount entries, every entry is a plain decimal number (digits only, no sign, no spaces,
// no leading zeros) that is listed in allowed[], and no entry appears twice.
// On false, pins and count must not be used
inline bool parsePinList(const char* text, const int* allowed, int allowedCount, int maxCount, int* pins,
                         int* count) {
  int n = 0;
  const char* p = text;

  while (true) {
    if (n >= maxCount) {
      return false;
    }

    // one token: 1..2 digits, no leading zero unless it is "0" itself
    int digits = 0;
    int value = 0;

    while (*p >= '0' && *p <= '9') {
      value = value * 10 + (*p - '0');
      digits++;
      p++;

      if (digits > 2) {
        return false;
      }
    }

    if (digits == 0 || (digits > 1 && p[-digits] == '0')) {
      return false;
    }

    bool isAllowed = false;
    for (int i = 0; i < allowedCount; i++) {
      if (allowed[i] == value) {
        isAllowed = true;
        break;
      }
    }

    if (!isAllowed) {
      return false;
    }

    for (int i = 0; i < n; i++) {
      if (pins[i] == value) {
        return false;
      }
    }

    pins[n++] = value;

    if (*p == '\0') {
      break;
    }

    if (*p != ',') {
      return false;
    }

    p++;  // a trailing comma leaves an empty token, which the next round rejects
  }

  *count = n;

  return true;
}

enum Command {
  CMD_NONE,           // not for us: ignore
  CMD_CAPS,           // ?caps
  CMD_SET_PINS,       // !set|pins|... with a valid list (pins/count are filled in)
  CMD_SET_PINS_BAD,   // !set|pins|... with an invalid list
  CMD_APPLY,          // !apply
  CMD_DEFAULTS        // !defaults
};

// Decides what a complete line means. For CMD_SET_PINS the validated list is returned in pins/count
inline Command parseCommand(const char* line, const int* allowed, int allowedCount, int maxCount, int* pins,
                            int* count) {
  if (strcmp(line, "?caps") == 0) {
    return CMD_CAPS;
  }

  if (strcmp(line, "!apply") == 0) {
    return CMD_APPLY;
  }

  if (strcmp(line, "!defaults") == 0) {
    return CMD_DEFAULTS;
  }

  const char* setPins = "!set|pins|";

  if (strncmp(line, setPins, strlen(setPins)) == 0) {
    return parsePinList(line + strlen(setPins), allowed, allowedCount, maxCount, pins, count) ? CMD_SET_PINS
                                                                                            : CMD_SET_PINS_BAD;
  }

  return CMD_NONE;
}

#endif
