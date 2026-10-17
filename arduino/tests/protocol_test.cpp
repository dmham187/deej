// Host-side test of the command parsing in arduino/deej-esp32c3/deej_protocol.h. No Arduino needed:
//
//   g++ -std=c++11 -Wall -Wextra -o protocol_test arduino/tests/protocol_test.cpp && ./protocol_test
//
// Exit code 0 means all checks passed.

#include <stdio.h>
#include <string.h>

#include "../deej-esp32c3/deej_protocol.h"

static int failures = 0;
static int checks = 0;

#define CHECK(condition)                                                    \
  do {                                                                      \
    checks++;                                                               \
    if (!(condition)) {                                                     \
      failures++;                                                           \
      printf("FAILED line %d: %s\n", __LINE__, #condition);                 \
    }                                                                       \
  } while (0)

static const int ALLOWED[] = {0, 1, 2, 3, 4};
static const int ALLOWED_COUNT = 5;
static const int MAX = 8;

static bool pinList(const char* text, int expectCount = -1, const int* expectPins = NULL) {
  int pins[16] = {0};
  int count = 0;
  bool ok = parsePinList(text, ALLOWED, ALLOWED_COUNT, MAX, pins, &count);

  if (ok && expectCount >= 0) {
    if (count != expectCount) {
      return false;
    }

    for (int i = 0; i < count; i++) {
      if (pins[i] != expectPins[i]) {
        return false;
      }
    }
  }

  return ok;
}

static Command command(const char* line, int* pins, int* count) {
  return parseCommand(line, ALLOWED, ALLOWED_COUNT, MAX, pins, count);
}

// feeds a whole string and returns the lines that came out
static int feedAll(LineReader& reader, const char* data, size_t length, char lines[][PROTOCOL_MAX_LINE + 1],
                   int maxLines) {
  int found = 0;

  for (size_t i = 0; i < length; i++) {
    if (reader.feed(data[i]) && found < maxLines) {
      strcpy(lines[found++], reader.line());
    }
  }

  return found;
}

static void testPinLists() {
  const int a[] = {0, 1, 2, 3, 4};
  const int b[] = {4, 0};
  const int c[] = {3};

  CHECK(pinList("0,1,2,3,4", 5, a));
  CHECK(pinList("4,0", 2, b));
  CHECK(pinList("3", 1, c));

  // empty, malformed
  CHECK(!pinList(""));
  CHECK(!pinList(","));
  CHECK(!pinList("0,"));
  CHECK(!pinList(",0"));
  CHECK(!pinList("0,,1"));
  CHECK(!pinList("0 ,1"));
  CHECK(!pinList(" 0"));
  CHECK(!pinList("0, 1"));
  CHECK(!pinList("-1"));
  CHECK(!pinList("+1"));
  CHECK(!pinList("1.0"));
  CHECK(!pinList("0x1"));
  CHECK(!pinList("a"));
  CHECK(!pinList("1;2"));
  CHECK(!pinList("01"));
  CHECK(!pinList("00"));
  CHECK(!pinList("100"));
  CHECK(!pinList("99999999999999999999"));

  // not allowed
  CHECK(!pinList("5"));
  CHECK(!pinList("0,1,18"));
  CHECK(!pinList("9"));

  // duplicates
  CHECK(!pinList("1,1"));
  CHECK(!pinList("0,1,2,1"));

  // too many (allowed has only 5 distinct pins, so use a wider allowed list)
  const int wide[] = {0, 1, 2, 3, 4, 5, 6, 7, 8, 9};
  int pins[16];
  int count = 0;

  CHECK(parsePinList("0,1,2,3,4,5,6,7", wide, 10, 8, pins, &count) && count == 8);
  CHECK(!parsePinList("0,1,2,3,4,5,6,7,8", wide, 10, 8, pins, &count));
  CHECK(!parsePinList("0,1,2,3,4,5,6,7,", wide, 10, 8, pins, &count));
}

static void testCommands() {
  int pins[MAX];
  int count = 0;

  CHECK(command("?caps", pins, &count) == CMD_CAPS);
  CHECK(command("!apply", pins, &count) == CMD_APPLY);
  CHECK(command("!defaults", pins, &count) == CMD_DEFAULTS);

  CHECK(command("!set|pins|0,2,4", pins, &count) == CMD_SET_PINS);
  CHECK(count == 3 && pins[0] == 0 && pins[1] == 2 && pins[2] == 4);

  CHECK(command("!set|pins|0,0", pins, &count) == CMD_SET_PINS_BAD);
  CHECK(command("!set|pins|", pins, &count) == CMD_SET_PINS_BAD);
  CHECK(command("!set|pins|5", pins, &count) == CMD_SET_PINS_BAD);
  CHECK(command("!set|pins|1,2,x", pins, &count) == CMD_SET_PINS_BAD);

  // not commands
  CHECK(command("", pins, &count) == CMD_NONE);
  CHECK(command("?CAPS", pins, &count) == CMD_NONE);
  CHECK(command("?caps ", pins, &count) == CMD_NONE);
  CHECK(command("?caps|1", pins, &count) == CMD_NONE);
  CHECK(command("!apply|now", pins, &count) == CMD_NONE);
  CHECK(command("!set|pins", pins, &count) == CMD_NONE);
  CHECK(command("!set|other|1", pins, &count) == CMD_NONE);
  CHECK(command("!set|", pins, &count) == CMD_NONE);
  CHECK(command("123|456", pins, &count) == CMD_NONE);
  CHECK(command("!info|hello|fw=0.3.0", pins, &count) == CMD_NONE);
  CHECK(command("garbage", pins, &count) == CMD_NONE);
}

static void testLineReader() {
  char lines[8][PROTOCOL_MAX_LINE + 1];

  {
    // CRLF and LF both end a line
    LineReader reader;
    const char* data = "?caps\r\n!apply\n!defaults\r\n";
    int n = feedAll(reader, data, strlen(data), lines, 8);

    CHECK(n == 3);
    CHECK(strcmp(lines[0], "?caps") == 0);
    CHECK(strcmp(lines[1], "!apply") == 0);
    CHECK(strcmp(lines[2], "!defaults") == 0);
  }

  {
    // bytes arriving one at a time, with empty lines in between
    LineReader reader;
    const char* data = "\r\n\n?caps\r\n\r\n";
    int n = feedAll(reader, data, strlen(data), lines, 8);

    CHECK(n == 1 && strcmp(lines[0], "?caps") == 0);
  }

  {
    // exactly 64 characters are fine, 65 are dropped without a trace; the next line is intact
    char data[200];
    size_t used = 0;

    for (int i = 0; i < PROTOCOL_MAX_LINE; i++) data[used++] = 'a';
    data[used++] = '\r';
    data[used++] = '\n';
    for (int i = 0; i < PROTOCOL_MAX_LINE + 1; i++) data[used++] = 'b';
    data[used++] = '\r';
    data[used++] = '\n';
    memcpy(data + used, "?caps\r\n", 7);
    used += 7;

    LineReader reader;
    int n = feedAll(reader, data, used, lines, 8);

    CHECK(n == 2);
    CHECK(strlen(lines[0]) == PROTOCOL_MAX_LINE);
    CHECK(strcmp(lines[1], "?caps") == 0);
  }

  {
    // a very long line without any line ending, then a valid one after a newline
    LineReader reader;
    int found = 0;

    for (int i = 0; i < 100000; i++) {
      found += reader.feed('x') ? 1 : 0;
    }

    CHECK(found == 0);
    CHECK(!reader.feed('\n'));
    CHECK(reader.feed('?') == false);

    const char* rest = "caps\n";
    bool ready = false;

    for (size_t i = 0; i < strlen(rest); i++) ready = reader.feed(rest[i]);

    CHECK(ready && strcmp(reader.line(), "?caps") == 0);
  }

  {
    // control characters, NUL and bytes >= 0x80 poison the line (no truncated "?caps" through a NUL)
    LineReader reader;
    const char data[] = {'?', 'c', 'a', 'p', 's', '\0', 'x', '\n', '?', 'c', 'a', 'p', 's', (char)0xff, '\n',
                         '\t', '!', 'a', 'p', 'p', 'l', 'y', '\n', '!', 'a', 'p', 'p', 'l', 'y', '\n'};
    int n = feedAll(reader, data, sizeof(data), lines, 8);

    CHECK(n == 1 && strcmp(lines[0], "!apply") == 0);
  }

  {
    // a line that was cut off by a restart of the PC side is simply garbage up to the next newline
    LineReader reader;
    const char* data = "!set|pi?caps\n!apply\n";
    int n = feedAll(reader, data, strlen(data), lines, 8);

    CHECK(n == 2);
    CHECK(strcmp(lines[0], "!set|pi?caps") == 0);
    int pins[MAX];
    int count = 0;
    CHECK(command(lines[0], pins, &count) == CMD_NONE);
  }
}

int main() {
  testPinLists();
  testCommands();
  testLineReader();

  printf("%d checks, %d failed\n", checks, failures);

  return failures == 0 ? 0 : 1;
}
