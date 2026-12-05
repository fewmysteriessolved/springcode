# /themes: switchable colour themes — design (short)

## Intent
The owner wants a choice of looks: today's warm orange/brown **Spring** theme, a **Meta** theme (Spring's structure with Meta's blue gradient instead of orange), and a **Crush** theme (Charm's Crush colours, from the official charmtone palette). It starts the "themes" part of opencode-parity Project 7.

## Goals
- `/themes` opens a picker listing Spring, Meta, Crush. Moving the cursor recolours the whole UI live (preview); Enter keeps it; Esc restores the theme you had.
- The choice persists as `"theme": "<name>"` in `springcode.jsonc` (via the existing `saveSpring`), and is applied at startup.
- Everything coloured follows the theme: styles in `internal/ui`, the sidebar sections (logo and context-bar gradients, model), dialogs, status bar, settings, stats, permissions, and glamour's inline-code colour.

## Non-goals
- User-defined theme files, light themes, or opencode's theme catalogue.
- Honouring opencode's own `theme` key (its names don't match ours).

## Anti-goals
- A restart to switch themes (stops background shells and sub-agents).
- Any part of the screen keeping the old colours after a switch.

## Approaches
- **A — live switch (chosen by the owner).** Colours become swappable at runtime; styles are rebuilt and the chat re-rendered on change. More work (13 files touch colours), but gives preview and is what Project 7 needs anyway.
- **B — save and restart like `/cd`.** Cheap, colours stay fixed at startup, but no preview and a restart kills running jobs. Rejected.

## Palettes (Claude's proposal; owner can adjust)

| Role (palette field) | Spring | Meta | Crush |
|---|---|---|---|
| Accent | `#FF9233` | `#0082FB` | `#6B50FF` Charple |
| Highlight | `#FFC46B` | `#66B8FF` | `#FF60FF` Dolly |
| Secondary | `#E0651F` | `#0064E0` | `#8B75FF` Hazy |
| Sienna (user bar) | `#A0522D` | `#0047A8` | `#4A30D9` Jelly |
| Border | `#6F4E37` | `#1C3A63` | `#3A3943` Charcoal |
| Dim | `#A8998A` | `#8A99AD` | `#858392` Squid |
| Cream (user text) | `#FFFDF5` | `#F5FAFF` | `#FFFAF1` Butter |
| Ink | `#181736` | `#181736` | `#201F26` Pepper |
| Teal (added) | `#45F7F5` | `#45F7F5` | `#00FFB2` Julep |
| Red (removed, errors) | `#FF5F87` | `#FF5F87` | `#FF577D` Coral |
| Panel (tool output bg) | `#2A2520` | `#1A2230` | `#201F26` Pepper |

Gradients keep their current shape: logo = Highlight → Accent → Secondary → Sienna → Border; context bar = Highlight → Accent → Sienna.

## Calls made by Claude
- Theme names are lower-case in config (`spring`, `meta`, `crush`); an unknown or missing name falls back to `spring` silently.
- With `configSource: opencode` the choice lasts the session only, as other settings do.
- The picker reuses the existing dialog/picker look; the current theme is marked.

## Left to the builder
How colours become swappable (e.g. a current-theme value in `palette` plus a style-rebuild function), how cached renders are invalidated, and test shape.
