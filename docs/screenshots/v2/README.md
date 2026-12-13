# UI v2 screenshots

These 88 PNG files show 22 launcher scenarios in light and dark themes at
1280×800 and 1024×680. They are rendered by Mujica from UI fixtures; device
states, application names, resources and task progress illustrate the interface.
They do not show a live iOS guest.

Generate the matrix from the repository root:

```sh
SINAPIS_SCREENSHOT_DIR=docs/screenshots/v2 go test -mod=vendor ./internal/app -run TestRenderSpecificationScreens -count=1
```

The matrix covers empty/running/preparing devices, a hovered card, list view,
three creation steps, task logs, device overview/apps, engines, all seven settings
sections, and all three first-run screens. `device-hover` places the pointer over
the main card's stage after entry motion settles.

Visual review corrected the contact shadow, window-control contrast, onboarding
caption clearance, drawer top inset, overview columns and DropZone switch placement.
Real guest frame sampling, native host startup/memory/GPU and live 120Hz behavior
are recorded separately from these fixtures.
