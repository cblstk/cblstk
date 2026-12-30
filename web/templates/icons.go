package templates

// Icon is a glyph of the icon font. Icons only repeat what the text beside them
// says: a screen reader never reads them, and they never stand alone.
type Icon rune

// The icons there are, by what they are used for, with their names in Nerd Fonts.
// To add one, write it down in web/static/fonts/symbols.txt too and run
// `make icons` (see the README.md there).
const (
	// Places
	IconServer    Icon = 0xF048B // nf-md-server
	IconNewServer Icon = 0xF0490 // nf-md-server_plus
	IconOverview  Icon = 0xF056E // nf-md-view_dashboard
	IconConsole   Icon = 0xF018D // nf-md-console
	IconFiles     Icon = 0xF024B // nf-md-folder
	IconMods      Icon = 0xF0431 // nf-md-puzzle
	IconBackups   Icon = 0xF006F // nf-md-backup_restore
	IconSettings  Icon = 0xF0493 // nf-md-cog
	IconUsers     Icon = 0xF0849 // nf-md-account_group
	IconProviders Icon = 0xF0306 // nf-md-key
	IconAlerts    Icon = 0xF009A // nf-md-bell
	IconOffsite   Icon = 0xF0167 // nf-md-cloud_upload
	IconOlder     Icon = 0xF02DA // nf-md-history
	IconAccount   Icon = 0xF0009 // nf-md-account_circle

	// Actions
	IconStart     Icon = 0xF040A // nf-md-play
	IconStop      Icon = 0xF04DB // nf-md-stop
	IconSend      Icon = 0xF048A // nf-md-send
	IconSave      Icon = 0xF0193 // nf-md-content_save
	IconAdd       Icon = 0xF0415 // nf-md-plus
	IconDelete    Icon = 0xF01B4 // nf-md-delete
	IconRename    Icon = 0xF0455 // nf-md-rename_box
	IconUpdate    Icon = 0xF0737 // nf-md-arrow_up_bold
	IconAgain     Icon = 0xF0450 // nf-md-refresh
	IconRestore   Icon = 0xF099B // nf-md-restore
	IconUpload    Icon = 0xF0552 // nf-md-upload
	IconNewFolder Icon = 0xF0257 // nf-md-folder_plus
	IconSearch    Icon = 0xF0349 // nf-md-magnify
	IconShow      Icon = 0xF0208 // nf-md-eye
	IconConfirm   Icon = 0xF012C // nf-md-check
	IconRefuse    Icon = 0xF0156 // nf-md-close
	IconOn        Icon = 0xF0521 // nf-md-toggle_switch
	IconOff       Icon = 0xF0522 // nf-md-toggle_switch_off
	IconLink      Icon = 0xF0339 // nf-md-link_variant
	IconUnlink    Icon = 0xF033A // nf-md-link_variant_off
	IconLogIn     Icon = 0xF0342 // nf-md-login
	IconLogOut    Icon = 0xF0343 // nf-md-logout
	IconPasskey   Icon = 0xF0237 // nf-md-fingerprint
	IconPassword  Icon = 0xF0773 // nf-md-lock_reset
	IconTwoFactor Icon = 0xF099D // nf-md-shield_lock
	IconAdmin     Icon = 0xF088F // nf-md-shield_account

	// The navigation
	IconMenu      Icon = 0xF035C // nf-md-menu
	IconCollapse  Icon = 0xF013D // nf-md-chevron_double_left
	IconExpand    Icon = 0xF013E // nf-md-chevron_double_right
	IconKeys      Icon = 0xF030C // nf-md-keyboard
	IconKeysOff   Icon = 0xF0310 // nf-md-keyboard_off
	IconShortcuts Icon = 0xF02D7 // nf-md-help_circle

	// The themes
	IconThemeAuto  Icon = 0xF1396 // nf-md-circle_half_full
	IconThemeLight Icon = 0xF05A8 // nf-md-white_balance_sunny
	IconThemeDark  Icon = 0xF0594 // nf-md-weather_night
)
