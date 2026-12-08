# cblstk logo usage snippets

## templ layout head
```html
<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">
```

## README (theme-aware lockup)
```html
<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>
```

## Org avatar PNG (GitHub needs raster)
```sh
rsvg-convert -w 512 -h 512 docs/brand/cblstk-mark.svg -o avatar.png
```
