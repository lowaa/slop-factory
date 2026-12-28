// Runs one transcribe.cpp model for Slop Voice, which talks to it over stdin and
// stdout: internal/transcribecpp is the other side, and says what the messages are.
//
//   transcribe-host MODEL THREADS [CARD]
//
// CARD is a PCI address, such as 0000:03:00.0. Without one it runs on the CPU.
#include <math.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "transcribe.h"

// The numbers go as they are in memory, and the other side reads them as little-endian.
_Static_assert(__BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__, "for little-endian machines");

enum { DONE = 0, FAILED = 1, NO_CARD = 2 };
enum { TRANSCRIBE = 1 };  // any other byte between requests is a cancel that came too late

static FILE *in, *out;

// need ends the program if it can't go on: whoever started it is gone or starts another.
static void need(int ok) {
  if (!ok) exit(1);
}

static uint32_t get_u32(void) {
  uint32_t n;
  need(fread(&n, sizeof n, 1, in) == 1);
  return n;
}

// Message is one to the other side, put together before it is sent with its length.
typedef struct {
  char *data;
  size_t size;
  FILE *to;
} Message;

static void begin(Message *m, uint8_t status) {
  need((m->to = open_memstream(&m->data, &m->size)) != NULL);
  putc(status, m->to);
}

static void put_u32(Message *m, uint32_t n) { fwrite(&n, sizeof n, 1, m->to); }

static void put_text(Message *m, const char *text) {
  size_t n = text ? strlen(text) : 0;
  put_u32(m, (uint32_t)n);
  if (n) fwrite(text, 1, n, m->to);
}

static void send(Message *m) {
  need(fclose(m->to) == 0);
  uint32_t n = (uint32_t)m->size;
  need(fwrite(&n, sizeof n, 1, out) == 1 && fwrite(m->data, 1, m->size, out) == m->size && fflush(out) == 0);
  explicit_bzero(m->data, m->size);
  free(m->data);
}

// cancelled is asked while a request is worked on. The other side sends nothing then,
// but a byte to cancel it, or the end when it is done with us.
static bool cancelled(void *unused) {
  (void)unused;
  struct pollfd p = {.fd = fileno(in), .events = POLLIN};
  return poll(&p, 1, 0) > 0;
}

// find is the device at a PCI address, or NULL.
static transcribe_device_t find(const char *card) {
  for (int i = 0; i < transcribe_device_count(); i++) {
    transcribe_device_t device = transcribe_device_get(i);
    struct transcribe_device_info info;
    transcribe_device_info_init(&info);
    if (transcribe_device_get_info(device, &info) == TRANSCRIBE_OK && info.device_id && strcmp(info.device_id, card) == 0 &&
        strcmp(info.kind, "vulkan") == 0)
      return device;
  }
  return NULL;
}

static int load(const char *model, int threads, const char *card, struct transcribe_session **session) {
  struct transcribe_backend_init_params backends;
  transcribe_backend_init_params_init(&backends);
  backends.allowed_backends = card ? TRANSCRIBE_BACKEND_MASK_CPU | TRANSCRIBE_BACKEND_MASK_VULKAN : TRANSCRIBE_BACKEND_MASK_CPU;
  if (transcribe_init_backends_ex(&backends) != TRANSCRIBE_OK) return FAILED;
  struct transcribe_model_load_params how;
  transcribe_model_load_params_init(&how);
  how.backend = TRANSCRIBE_BACKEND_CPU;
  if (card) {
    how.backend = TRANSCRIBE_BACKEND_VULKAN;
    // NULL would have it choose a card for itself.
    if (!(how.device = find(card))) return NO_CARD;
  }
  struct transcribe_session_params with;
  transcribe_session_params_init(&with);
  with.n_threads = threads;
  if (transcribe_open(model, &how, &with, session) != TRANSCRIBE_OK) return FAILED;
  if (card && transcribe_model_device(transcribe_get_model(*session)) != how.device) return NO_CARD;
  transcribe_set_abort_callback(*session, cancelled, NULL);
  return DONE;
}

// answer has the text, and if the model tells how sure it is, its words and the tokens
// that they are made of.
static void answer(struct transcribe_session *session) {
  Message m;
  begin(&m, DONE);
  put_text(&m, transcribe_full_text(session));
  int words = transcribe_n_words(session), tokens = transcribe_n_tokens(session);
  if (transcribe_returned_timestamp_kind(session) != TRANSCRIBE_TIMESTAMPS_TOKEN) words = tokens = 0;
  put_u32(&m, (uint32_t)words);
  for (int i = 0; i < words; i++) {
    struct transcribe_word word;
    transcribe_word_init(&word);
    need(transcribe_get_word(session, i, &word) == TRANSCRIBE_OK);
    put_text(&m, word.text);
  }
  put_u32(&m, (uint32_t)tokens);
  for (int i = 0; i < tokens; i++) {
    struct transcribe_token token;
    transcribe_token_init(&token);
    need(transcribe_get_token(session, i, &token) == TRANSCRIBE_OK);
    put_u32(&m, (uint32_t)token.word_index);
    fwrite(&token.p, sizeof token.p, 1, m.to);
    put_text(&m, token.text);
  }
  send(&m);
}

static void transcribe(struct transcribe_session *session) {
  uint32_t terms = get_u32();
  char **vocabulary = calloc(terms + 1u, sizeof *vocabulary);
  need(vocabulary != NULL);
  for (uint32_t i = 0; i < terms; i++) {
    uint32_t n = get_u32();
    need((vocabulary[i] = calloc((size_t)n + 1, 1)) != NULL);
    need(fread(vocabulary[i], 1, n, in) == n);
  }
  uint32_t samples = get_u32();
  need(samples <= INT32_MAX);
  // One more than there are, as malloc may answer 0 with NULL.
  int16_t *pcm = malloc(((size_t)samples + 1) * sizeof *pcm);
  float *audio = malloc(((size_t)samples + 1) * sizeof *audio);
  need(pcm && audio && fread(pcm, sizeof *pcm, samples, in) == samples);
  for (uint32_t i = 0; i < samples; i++) audio[i] = (float)pcm[i] / 32768.0f;
  explicit_bzero(pcm, samples * sizeof *pcm);
  free(pcm);

  struct transcribe_run_params how;
  transcribe_run_params_init(&how);
  how.language = "en";
  how.vocabulary = (const char *const *)vocabulary;
  how.n_vocabulary = (int32_t)terms;
  // A transcript that was cut short is a failure too: half of what was said may mean
  // something else.
  transcribe_status status = transcribe_run(session, audio, (int)samples, &how);
  explicit_bzero(audio, samples * sizeof *audio);
  free(audio);
  for (uint32_t i = 0; i < terms; i++) free(vocabulary[i]);
  free(vocabulary);
  if (status == TRANSCRIBE_OK) {
    answer(session);
    return;
  }
  Message m;
  begin(&m, FAILED);
  send(&m);
}

int main(int argc, char **argv) {
  if (argc != 3 && argc != 4) return 2;
  // stdout is for the messages alone: anything a library prints goes to stderr.
  int fd = dup(STDOUT_FILENO);
  need(fd >= 0 && dup2(STDERR_FILENO, STDOUT_FILENO) >= 0);
  // Unbuffered, so that what cancelled looks at is all there is.
  need((in = stdin) && setvbuf(in, NULL, _IONBF, 0) == 0 && (out = fdopen(fd, "wb")) != NULL);
  transcribe_log_set(NULL, NULL);

  struct transcribe_session *session = NULL;
  int status = load(argv[1], atoi(argv[2]), argc == 4 ? argv[3] : NULL, &session);
  Message m;
  begin(&m, (uint8_t)status);
  put_text(&m, status == DONE ? transcribe_model_arch_string(transcribe_get_model(session)) : "");
  put_text(&m, status == DONE ? transcribe_model_variant_string(transcribe_get_model(session)) : "");
  send(&m);
  if (status != DONE) return 1;
  for (int op; (op = getc(in)) != EOF;)
    if (op == TRANSCRIBE) transcribe(session);
  transcribe_close(session);
  return 0;
}
