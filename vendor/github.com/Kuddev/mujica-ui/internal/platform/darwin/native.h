#ifndef MUJICA_INTERNAL_PLATFORM_DARWIN_NATIVE_H
#define MUJICA_INTERNAL_PLATFORM_DARWIN_NATIVE_H

/* How far below the middle of a label's line box its baseline sits, in font sizes.
 * The same constant as platform.BaselineBelowCenter, which every backend places its
 * text by; internal/platform/baseline_test.go keeps the two equal. */
#define MUJICA_BASELINE_BELOW_CENTER 0.378

#include <stddef.h>
#include <stdint.h>

typedef struct {
    float x;
    float y;
    float width;
    float height;
    float red;
    float green;
    float blue;
    float alpha;
    float corner_radius;
    float reserved0;
    float reserved1;
    float reserved2;
    // The colors of a triangle's second and third corner. A triangle's first
    // is red..alpha; a flat triangle repeats it here. Zero for a rectangle.
    float shade1_red;
    float shade1_green;
    float shade1_blue;
    float shade1_alpha;
    float shade2_red;
    float shade2_green;
    float shade2_blue;
    float shade2_alpha;
} mujica_rectangle;

typedef struct {
    double width;
    double height;
    double ascent;
    double descent;
    double leading;
} mujica_text_metrics;

// mujica_text_line is one line of text the platform shaped once: the CoreText
// line, the string it was made from (for cluster boundaries) and its metrics. The
// engine's cache, the label drawing and the native editor all hold the same one. It is
// reference counted: the creator owns one reference.
typedef struct mujica_text_line {
    void *line;   // CTLineRef
    void *string; // CFStringRef
    double width;
    double ascent;
    double descent;
    int references;
    // italic says the line was asked for in italics: glyphs of a font that has no italic
    // face (the CJK fallback, say) are slanted when it is drawn.
    int italic;
} mujica_text_line;

typedef struct {
    const unsigned char *utf8;
    size_t utf8_length;
    int copy_override;
    float x;
    float y;
    float width;
    float height;
    float font_size;
    float font_weight;
    int alignment;
    float red;
    float green;
    float blue;
    float alpha;
    size_t selected_start;
    size_t selected_length;
    size_t marked_start;
    size_t marked_length;
    int has_marked_text;
    int multiline;
    int enabled;
    int secure;
    // A character-cell terminal's preedit surface: fixed-pitch font, no caret
    // or selection, raw key delivery.
    int terminal;
    // A component paints the multi-line caret and selection itself. Keep the
    // platform editor's single-line overlays hidden while retaining input, IME
    // and clipboard behavior.
    int hide_native_overlays;
	int mono_face;
    // The width of one terminal cell, which a terminal's preedit text is laid on.
    float cell_width;
    // The row of a terminal's field, counted from its top, on which the preedit's glyphs
    // stand (platform.TextInput.Baseline); 0 for every other field.
    float baseline;
    // Printable Option chords become raw key events carrying their base
    // character, so terminal encoders can send Escape-prefixed Meta input.
    int alt_sends_escape;
    // Presses and releases of every key, modifier keys included.
    int key_releases;
    // Navigation keys (Up, Down, PageUp, PageDown) reach the application raw.
    int navigation_keys;
    // The field lays its rows out itself: the pointer places its caret, row
    // movement keys reach the application raw, and input-method windows go to
    // the caret rectangle (top-left origin, like x and y).
    int placed;
    float caret_x;
    float caret_y;
    float caret_width;
    float caret_height;
    // The canvas layer the editor draws in: a surface on a higher layer (a
    // popup over the field) covers its caret and text.
    uint16_t layer;
} mujica_text_input_config;

// mujica_text_run colors a stretch of a fixed-pitch label: the next `bytes` bytes
// of its text, starting at cell `column` and spanning `cells` columns.
typedef struct {
    uint32_t column;
    uint32_t bytes;
    uint32_t cells;
    uint32_t flags;
    float weight;
    float red;
    float green;
    float blue;
    float alpha;
} mujica_text_run;

enum {
    MUJICA_RUN_ITALIC = 1,
    MUJICA_RUN_UNDERLINE = 2,
    MUJICA_RUN_STRIKE = 4,
    // Shape the run as one line and fit it to its cell span, so the font's
    // ligatures appear instead of one glyph per cell.
    MUJICA_RUN_LIGATURES = 8,
};

enum {
    MUJICA_LABEL_MONO = 1,
    MUJICA_LABEL_BITMAP = 2,
    // The label may only paint inside clip_x/clip_y/clip_width/clip_height.
    MUJICA_LABEL_CLIPPED = 8,
    MUJICA_LABEL_ITALIC = 16,
};

typedef struct {
    const unsigned char *utf8;
    size_t utf8_length;
    float x;
    float y;
    float width;
    float height;
    float font_size;
    float font_weight;
    float red;
    float green;
    float blue;
    float alpha;
    uint16_t layer;
    // mono_face is the gfx.MonoFace of a fixed-pitch label: 0 system, 1 classic,
    // or a family registered with mujica_register_mono_family.
    uint16_t mono_face;
    // The generation of the interface font the proportional text was laid out in
    // (platform.TextLabel.FontGeneration): a label picture made in another one is stale.
    uint32_t font_generation;
    // Fixed-pitch grid lines: flags (MUJICA_LABEL_MONO), the column pitch and the
    // per-run colors. run_count is 0 for an ordinary label.
    const mujica_text_run *runs;
    size_t run_count;
    float cell_width;
    uint32_t flags;
    const unsigned char *bitmap;
    size_t bitmap_length;
    uint32_t bitmap_width;
    uint32_t bitmap_height;
    uint32_t bitmap_stride;
    uint64_t bitmap_id;
    uint32_t bitmap_version;
    // bitmap_upload is nonzero when bitmap carries pixels to compare or upload.
    uint32_t bitmap_upload;
    float clip_x;
    float clip_y;
    float clip_width;
    float clip_height;
    // Where layout put the text, less x and y, in logical pixels (platform.TextLabel.OriginX).
    float origin_x;
    float origin_y;
    // baseline is the row a fixed-pitch label's glyphs stand on, counted from the top of
    // the label in logical pixels (platform.TextLabel.Baseline); 0 for every other label,
    // which stands on the row all proportional text shares.
    float baseline;
    // When quad holds any value other than all zeros the label paints that
    // shape instead of x, y, width, height: the four corners in the order
    // top-left, top-right, bottom-left, bottom-right, in logical pixels, and the
    // straight RGBA colour multiplied into the pixels at each corner
    // (platform.TextLabel.Quad). x, y, width and height stay the rasterisation
    // box, so the picture of the label is what the quad places.
    float quad[8];
    float tint[16];
    // shapes_before is how many shape instances the frame painted before this
    // label (platform.TextLabel.ShapesBefore): the composite plan interleaves
    // text and shapes at that index.
    uint32_t shapes_before;
} mujica_text_label;

// mujica_clip is the region, in logical pixels, that one rectangle or triangle
// instance may paint. clipped is 0 for an instance no clip cuts; its other fields
// are then ignored.
typedef struct {
    float x;
    float y;
    float width;
    float height;
    uint32_t clipped;
} mujica_clip;

// A rectangle command draws the instances first..first+count-1, which share a
// layer and a clip; clipped, clip_x.. say which (see mujica_clip).
typedef struct {
    uint16_t layer;
    uint16_t kind;
    uint32_t first;
    uint32_t count;
    uint32_t clipped;
    float clip_x;
    float clip_y;
    float clip_width;
    float clip_height;
    // sequence is where this command falls in the frame's paint order. Commands
    // are drawn layer by layer, and in sequence order within a layer.
    uint32_t sequence;
} mujica_composite_command;

enum {
    MUJICA_COMPOSITE_RECTANGLES = 0,
    MUJICA_COMPOSITE_TEXT = 1,
};

typedef struct {
    uint8_t role;
    float x;
    float y;
    float width;
    float height;
    const char *label;
    size_t label_length;
    const char *value;
    size_t value_length;
    const char *hint;
    size_t hint_length;
    int focused;
    int disabled;
    int checked;
    int mixed;
    int selected;
    int expanded;
    int multiline;
    int read_only;
    int secure;
    // The control's identity (gfx.ID.Bits), echoed back by an accessibility action.
    uint64_t id;
    int focusable;
    int expandable;
    const char *description;
    size_t description_length;
    int level;
    int pos_in_set;
    int set_size;
    // 0 off, 1 polite, 2 assertive.
    int live;
    int range_set;
    double range_now;
    double range_min;
    double range_max;
    double range_step;
    // The selected span of a text field in UTF-16 units, as AppKit counts.
    int selection_valid;
    int selection_start;
    int selection_end;
    int text_length;
} mujica_accessibility_node;

// What an accessibility client asks of a node (mujicaAccessibilityAction).
enum {
    MUJICA_AX_PRESS = 1,
    MUJICA_AX_FOCUS = 2,
    MUJICA_AX_INCREMENT = 3,
    MUJICA_AX_DECREMENT = 4,
    MUJICA_AX_SET_NUMBER = 5,
    MUJICA_AX_SET_TEXT = 6,
    MUJICA_AX_SET_SELECTION = 7,
};

typedef struct {
    const char *title;
    int width;
    int height;
    int min_width;
    int min_height;
    double clear_red;
    double clear_green;
    double clear_blue;
    double clear_alpha;
    const unsigned char *shader_library;
    size_t shader_library_length;
    const mujica_rectangle *rectangles;
    // One clip per rectangle, or NULL when there are no rectangles.
    const mujica_clip *rectangle_clips;
    size_t rectangle_count;
    const mujica_text_label *text_labels;
    size_t text_label_count;
    const mujica_accessibility_node *accessibility;
    size_t accessibility_count;
    mujica_text_input_config text_input;
    int pointer_events_enabled;
    int resize_events_enabled;
    // Nonzero reports every move and size change of the content area through
    // mujicaFrameChanged.
    int frame_events_enabled;
    // Nonzero reports the window being minimized and restored through
    // mujicaWindowMinimized.
    int minimize_events_enabled;
    // Nonzero reports the window becoming visible or occluded (covered, minimized,
    // hidden, on another space) through mujicaWindowOccluded.
    int visibility_events_enabled;
    int key_events_enabled;
    int scroll_events_enabled;
    int modifier_taps_enabled;
    // Nonzero makes the window a target for files dragged from Finder.
    int file_drop_enabled;
    int redraw_events_enabled;
    int dynamic_text_input;
    int window_mode;
    float titlebar_height;
    float traffic_light_scale;
    int close_intercept_enabled;
    uintptr_t callback_handle;
    // Where a panel opens: the screen rectangle of its status item, in the
    // bottom-left-origin coordinates of Cocoa.
    int has_anchor;
    float anchor_x;
    float anchor_y;
    float anchor_width;
    float anchor_height;
    // Where the content area's top-left opens, in screen coordinates (y down
    // from the primary display's top edge).
    int has_origin;
    float origin_x;
    float origin_y;
} mujica_window_config;

int mujica_fragment_blends_premultiplied(const char *fragment_name);
void *mujica_offscreen_create(
    const unsigned char *shader_library,
    size_t shader_library_length,
    double width,
    double height,
    double scale,
    double red,
    double green,
    double blue,
    double alpha
);
int mujica_reference_text(const unsigned char *utf8, size_t length, double size, double weight, double scale,
                       size_t width, size_t height, unsigned char *pixels);
void mujica_override_default_integer(const char *key, int value, int remove);
void mujica_probe_type(const char *utf8);
void mujica_probe_front(void);
void mujica_probe_close(void);
int mujica_offscreen_set_rectangles(void *offscreen, const mujica_rectangle *rectangles, const mujica_clip *clips, size_t count);
int mujica_offscreen_set_labels(void *offscreen, const mujica_text_label *labels, size_t count);
size_t mujica_offscreen_label_texture_bytes(void *offscreen);
int mujica_offscreen_set_text_input(void *offscreen, mujica_text_input_config config);
int mujica_offscreen_render(
    void *offscreen,
    unsigned char *pixels,
    size_t capacity,
    size_t *width,
    size_t *height
);
void mujica_offscreen_release(void *offscreen);
int mujica_run(mujica_window_config config);
int mujica_application_begin(void);
int mujica_application_last_status(void);
void *mujica_application_open_window(mujica_window_config config);
/* Writes x, y, width, height of the window's content area in top-left screen
 * coordinates and returns 1, or returns 0 when there is no such window. Safe from
 * any thread; off the main thread it waits for it. */
int mujica_application_window_frame(void *window, double *out);
/* Puts the window's content area at x, y in top-left screen coordinates. */
void mujica_application_move_window(void *window, double x, double y);
/* Posts a content resize to the AppKit event loop. */
void mujica_application_set_window_size(void *window, double width, double height);
int mujica_application_set_fullscreen(void *window, int fullscreen);
int mujica_application_fullscreen(void *window);
int mujica_application_set_always_on_top(void *window, int enabled);
int mujica_application_run(void);
void mujica_application_close_all(void);
void mujica_application_close_window(void *window);
void mujica_application_hide_window(void *window);
void mujica_application_show_window(void *window);
void mujica_application_quit(void);
void mujica_application_post_status_remove(void *item);
void mujica_request_redraw(uintptr_t callback_handle);
int mujica_view_update_rectangles(
    void *view,
    const mujica_rectangle *rectangles,
    const mujica_clip *clips,
    size_t total_count,
    size_t first,
    size_t count,
    int rebuild,
    int render
);
/* Makes the window's Metal device, pipelines and textures again after the
 * renderer lost its resources; the scene must be sent again as a rebuild.
 * Returns 0 on success. */
int mujica_view_recover(void *view);
int mujica_view_update_labels(
    void *view,
    const mujica_text_label *labels,
    size_t count
);

/* The instance slots the renderer's rectangle buffers need for count
 * instances, given the slots they already hold: the same capacity while it
 * covers the count, doubled until it does otherwise. */
size_t mujica_rectangle_capacity(size_t capacity, size_t count);
int mujica_plan_composite(
    const mujica_rectangle *rectangles,
    const mujica_clip *clips,
    size_t rectangle_count,
    const uint16_t *text_layers,
    const uint32_t *text_shapes_before,
    size_t text_count,
    mujica_composite_command *commands,
    size_t command_capacity,
    size_t *command_count
);
int mujica_plan_label_reuse(
    const uint64_t *old_hashes,
    size_t old_count,
    const uint64_t *new_hashes,
    size_t new_count,
    int64_t *source
);
int mujica_view_update_accessibility(
    void *view,
    const mujica_accessibility_node *nodes,
    size_t count
);
void mujica_view_render(void *view);
void mujica_view_render_sync(void *view);
void mujica_view_close(void *view);
void mujica_view_close_confirmed(void *view);
int mujica_view_update_text(
    void *view,
    const unsigned char *utf8,
    size_t utf8_length,
    size_t selected_start,
    size_t selected_length,
    size_t marked_start,
    size_t marked_length,
    int has_marked_text,
    int render
);
int mujica_view_update_text_input(void *view, mujica_text_input_config text_input);
// mujica_view_update_text_input_keeping_composition mirrors the same editor
// again after its frame, caret or style moved, without ending the input
// method's composition. The application has already acknowledged the text and
// selection it passes, so a field that grows a row or is scrolled under the
// pointer keeps the pinyin, kana or hangul being composed.
int mujica_view_update_text_input_keeping_composition(void *view, mujica_text_input_config text_input);
int mujica_text_input_caret_should_blink(
    int enabled,
    size_t selected_length,
    int has_marked_text,
    int terminal,
    int hide_native_overlays
);
// mujica_text_input_should_interpret_key says whether a key goes to the text
// system instead of the application. A composing input method owns Enter and
// Escape; a single-line field keeps Tab's application routing.
int mujica_text_input_should_interpret_key(int enabled, int multiline, int composing, int key);
// mujica_text_input_row_key_is_raw says whether a key typed into a field that lays
// its rows out itself goes to the application as a raw key event (1) rather than
// to the text system, which knows one line: the keys that move between rows, and
// Command with Left and Right, which move to the ends of the row.
int mujica_text_input_row_key_is_raw(int placed, int composing, int key, int command);
// mujica_text_input_navigation_key_is_raw says whether a key typed into a field
// that asked for navigation keys reaches the application as a raw key event
// (1): Up, Down, PageUp and PageDown.
int mujica_text_input_navigation_key_is_raw(int navigation_keys, int composing, int key);
// mujica_terminal_key_routes_raw says whether a key typed into a terminal goes to
// the application as a raw key event (1) or to the text system (0).
int mujica_terminal_key_routes_raw(
    int composing,
    int named_key,
    int control,
    int command,
    int alt,
    int alt_sends_escape
);
// mujica_terminal_key_code names the key a character stands for, or 0 for text.
int mujica_terminal_key_code(unsigned short character);
// mujica_view_move_text_input moves the editor surface without disturbing a
// composition in progress.
int mujica_view_move_text_input(void *view, float x, float y, float width, float height);
int mujica_measure_text(
    const unsigned char *utf8,
    size_t utf8_length,
    double font_size,
    double font_weight,
    mujica_text_metrics *metrics
);
// mujica_text_line_create shapes UTF-8 text in the system font at a size and weight, with
// the font fallback CoreText picks per character; NULL when the text is not valid UTF-8.
// mujica_text_set_family names the family mujica_text_line_create shapes in, or "" (or
// NULL) for the system font. It copies the name; call it before any line is shaped.
void mujica_text_set_family(const char *family);
// mujica_text_set_thickening draws Mujica's text with a thicker stroke (nonzero, CoreText's
// font smoothing) or with the font's own outlines (zero). It returns whether the weight
// changed, so a caller can leave everything drawn with the old one alone.
int mujica_text_set_thickening(int thickening);
// mujica_text_system_thickening reports whether the user leaves the system's own font
// smoothing on (AppleFontSmoothing absent or nonzero; zero, or a value that is not a
// number, off). The engine starts its weight there, as AppKit's own text does.
int mujica_text_system_thickening(void);

mujica_text_line *mujica_text_line_create(const unsigned char *utf8, size_t length, double font_size, double font_weight);
mujica_text_line *mujica_text_line_create_style(const unsigned char *utf8, size_t length, double font_size, double font_weight, int italic);
void mujica_text_line_retain(mujica_text_line *line);
void mujica_text_line_release(mujica_text_line *line);
// Offsets are UTF-16 units of the string, as CoreText counts them; an offset inside a
// cluster stands for the start of that cluster. mujica_text_line_caret is the x of the
// caret there, and mujica_text_line_index_at the cluster boundary nearest x.
double mujica_text_line_caret(const mujica_text_line *line, size_t offset);
size_t mujica_text_line_index_at(const mujica_text_line *line, double x);
// mujica_text_line_selection writes the extents of [start, end) as (x, width) pairs, left
// to right, and returns how many it wrote (at most capacity): one, or several where the
// selection crosses a change of direction.
size_t mujica_text_line_selection(const mujica_text_line *line, size_t start, size_t end, double *spans, size_t capacity);
int mujica_text_line_rasterize(
    const mujica_text_line *line,
    double font_size,
    double scale,
    size_t width,
    size_t height,
    double red,
    double green,
    double blue,
    double alpha,
    unsigned char *pixels
);

// mujica_measure_mono reports the system fixed-pitch font's cell at a size: the advance of
// one character, the ascent, descent and leading of its line box, and the thickness of
// the strokes it draws its light and heavy box drawing lines with.
int mujica_measure_mono(double font_size, int mono_face, double *advance, double *ascent, double *descent, double *leading, double *rule, double *heavy);
// mujica_register_mono_family teaches what a mono_face number (2 and up) stands for: the
// installed family it draws in first (empty for a stack over a built-in face), whether
// that built-in face is the classic one, and the families that draw the characters the
// primary lacks, one name per line, in order. mujica_list_mono_families returns every
// installed fixed-pitch family, one per line, in memory the caller frees: a family
// that advances every printable ASCII character by one width, whatever its own
// metadata claims.
void mujica_register_mono_family(int face, const char *utf8, int classic, const char *fallbacks);
char *mujica_list_mono_families(void);
// mujica_list_font_families is the same for every installed family, fixed-pitch or not.
char *mujica_list_font_families(void);

#endif
