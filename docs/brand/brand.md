# cblstk brand

## Name
- Product: cblstk [cobblestack], written lowercase; full name "Cobblestack" in titles/meta
- Binary: cblstk; domain: cblstk.dev
- Hero: `cblstk [cobblestack]`, IPA [ˈkɒb.əl.stæk] below in smaller, dimmer text
- "stk" is always rendered in ember

## Typography
- JetBrains Mono everywhere (self-hosted woff2, no Google Fonts at runtime)
- Console font stack: "JetBrainsMono Nerd Font", "JetBrains Mono", monospace

## Colors (Rosé Pine based, dark is default)
Dark:
	--bg:        #191724  /* base */
	--surface:   #1F1D2E
	--overlay:   #26233A
	--console:   #13111C
	--text:      #E0DEF4
	--subtle:    #908CAA
	--muted:     #6E6A86
	--accent:    #EF8E7A  /* ember */
Light (Rosé Pine Dawn):
	--bg:        #FAF4ED
	--text:      #575279
	--accent:    #B4553F  /* darker ember for contrast */

## Server states
- running:  #9CCFD8 (foam)
- waking:   #F6C177 (gold)
- crashed:  #EB6F92 (love)
- sleeping: #6E6A86 (muted)
- State must also be shown as text or icon, never by color alone

## Logo
- Three stacked slabs, top slab in ember (the "awake" server)
- Variants: full, 32 px, 16 px favicon, on light background
- No Minecraft assets, logos or textures anywhere

## Theme switching
- Dark default; light via prefers-color-scheme or a user toggle stored per user
