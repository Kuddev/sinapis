#ifndef MUJICA_STATUS_ITEM_DARWIN_H
#define MUJICA_STATUS_ITEM_DARWIN_H

#include <stddef.h>
#include <stdint.h>

typedef struct {
    int size;
    const unsigned char *rgba;
    int template_image;
} mujica_status_icon;

/* One entry of a menu in the order the application numbered it: the entry,
 * then its submenu's entries. A NULL title is a separator. */
typedef struct {
    const char *title;
    int id;
    int disabled;
    int checked;
    int children;
} mujica_menu_entry;

/* Sets the Dock icon of a program that is not in an .app bundle. Returns 0 when
 * it did not. Main thread only. */
int mujica_application_set_icon(mujica_status_icon icon);
void *mujica_status_item_create(const char *tooltip, mujica_status_icon icon, uintptr_t callback_handle, int has_menu);
int mujica_status_item_set_icon(void *item, mujica_status_icon icon);
void mujica_status_item_set_tooltip(void *item, const char *tooltip);
/* Replaces the entries of the item's menu. The menu is attached when the item
 * is created with one; NULL or a count of zero leaves it empty. Main thread
 * only. */
void mujica_status_item_set_menu_entries(void *item, const mujica_menu_entry *entries, int count);

#endif
