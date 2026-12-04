#ifndef MUJICA_INTERNAL_PLATFORM_DARWIN_WEB_H
#define MUJICA_INTERNAL_PLATFORM_DARWIN_WEB_H

#include <stddef.h>
#include <stdint.h>

// mujica_application_window_view is the content view of a window opened by
// mujica_application_open_window, or NULL.
void *mujica_application_window_view(void *token);

// mujica_web_open puts a page over the view and returns it, or NULL with error (a malloc'd message)
// set. The page is owned by the view's hierarchy until mujica_web_close. main_frame_only says the
// bridge script is for the main frame alone (WebKit is also told to inject it there only). An
// ephemeral page keeps its data in a store in memory, which goes with the page.
void *mujica_web_open(void *view, uint32_t id, uintptr_t handle, const char *url, const char *html,
                    const char *base, const char *script, int main_frame_only, const char *scheme, int ephemeral, int direct,
                    void *private_store, char **error);
void *mujica_web_private_store(void);
void mujica_web_release_store(void *store);
int mujica_web_direct_supported(void);
void mujica_web_load(void *web, const char *url);
void mujica_web_load_html(void *web, const char *html, const char *base);
void mujica_web_reload(void *web);
void mujica_web_back(void *web);
void mujica_web_forward(void *web);
void mujica_web_eval(void *web, const char *script);
void mujica_web_eval_result(void *web, const char *script, uintptr_t handle, uint32_t page, uint64_t request);
void mujica_web_focus(void *web);
void mujica_web_set_top_corner_radius(void *web, double radius);
// mujica_web_close closes the page. Its unanswered scheme requests are let go too.
void mujica_web_close(void *web);

// mujica_web_cancel_scheme_tasks lets go of a page's unanswered scheme requests, for a page that goes
// away with its window before Close.
void mujica_web_cancel_scheme_tasks(void *web);

// mujica_web_place puts the page at a place in the view's top-left logical pixels. The first
// visible_count of the count rectangles (x, y, width, height each) are cut out of its picture, where
// Mujica's drawing shows through; all of them refuse the pointer, so Mujica gets it.
void mujica_web_place(void *web, int shown, double x, double y, double width, double height,
                    const double *cuts, size_t visible_count, size_t count);

// mujica_web_ready_later calls mujicaWebReady(handle) from the main loop once it is idle.
void mujica_web_ready_later(uintptr_t handle);

// mujica_web_scheme_answer finishes an asynchronous scheme request from any thread. The buffers are
// malloc'd and are freed here, whether the answer is used or the request has gone away.
void mujica_web_scheme_answer(uint64_t request, int status, char *headers, unsigned char *data, size_t length);

#endif
