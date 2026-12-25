<h1 align="center">Bloo</h1>

<p align="center"><b>Who said a Mac terminal can't look good?</b></p>

<p align="center">
A tiling terminal multiplexer for macOS that moves like <a href="https://hypr.land">Hyprland</a>.<br>
Panes glide, the cursor leaves a trail, and your shells keep running when you close the window.
</p>

![Five panes tiled over a wallpaper](docs/hero.png)

![Opening, focusing and tiling panes](docs/tour.gif)

## Hypermode

The cursor trail, driven by a small script that does nothing but move the cursor and leave dots behind it (with a longer trail than the default):

![The cursor drawing circles and stars](docs/cursor.gif)

And everything at once:

![Panes opening, zooming, swapping and sliding between workspaces](docs/hyper.gif)

## What it does

- **Tiles for you.** New panes split the focused one, and everything else springs out of the way.
- **Animates everything.** Opening, closing, moving, zooming and switching workspaces all use springs and curves you can change.
- **Glass panes** over your wallpaper, with a gradient border on the focused one.
- **Cursor trail**, modelled on kitty's.
- **Nine workspaces**, with sliding between them.
- **Sessions that survive.** A background server, `blood`, owns your shells. Close the window, open it again, and carry on.
- **Sleeps when idle.** If nothing on screen is changing, it stops drawing.

Terminal emulation is [Ghostty](https://github.com/ghostty-org/ghostty)'s `libghostty-vt`. Drawing is [Ebitengine](https://ebitengine.org) on Metal.

## Install

Bloo is early, so for now you build it yourself. You need macOS 13 or later, Go 1.27 and Zig 0.17.

```sh
git clone https://github.com/ghostty-org/ghostty
git clone https://github.com/ashenmistt/bloo
cd bloo
make run
```

The two folders must sit side by side. The first build also compiles `libghostty-vt`.

It uses [JetBrains Mono](https://www.jetbrains.com/lp/mono/) if you have it, and Menlo if not. Install Hack Nerd Font Mono as well if your prompt uses icons.

## Keys

| Keys | Action |
|---|---|
| `Cmd+Enter` | New pane |
| `Cmd+W` or `Cmd+Q` | Close pane |
| `Cmd+H/J/K/L` | Focus left, down, up, right |
| `Cmd+Ctrl+Shift+H/J/K/L` | Swap panes |
| `Cmd+Ctrl+H/J/K/L` | Resize |
| `Cmd+F` | Zoom the focused pane |
| `Cmd+1` to `Cmd+9` | Switch workspace |
| `Cmd+Shift+1` to `Cmd+Shift+9` | Move the pane to a workspace |
| `Cmd+V` | Paste |
| `Cmd+D` | Close the window, keep the shells |
| `Cmd+Shift+P` | Performance overlay |

## Config

`~/.config/bloo/config.toml`, reloaded when you save it. Everything is optional.

```toml
theme = "tokyo-night"   # or "catppuccin-mocha", "rose-pine"

[font]
size = 13

[gaps]
inner = 6
outer = 12

[border]
corner_radius = 10
gradient_color_a = "#7aa2f7"
gradient_color_b = "#bb9af7"

[colors]
background_opacity = 0.72

[cursor]
trail_decay_slow = 0.4   # higher is longer; hypermode uses 0.9

[keybinds]
new_pane = "cmd+enter"
```

## Not there yet

- Selecting and copying text
- Scrolling back through history
- Braille characters, so some graphs (like `btop`'s default) show as boxes
- A download you can just open

## License

[BSD 3-Clause](LICENSE), the same as Hyprland.
