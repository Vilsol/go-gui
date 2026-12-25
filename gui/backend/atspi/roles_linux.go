//go:build linux

package atspi

import "github.com/go-gui-org/go-gui/gui"

// AT-SPI2 roles: the position of each in AtspiRole (at-spi2-core
// atspi/atspi-constants.h). Clients know a role by this number only.
const (
	roleInvalid      uint32 = 0
	roleCheckBox     uint32 = 7
	roleColorChooser uint32 = 9
	roleComboBox     uint32 = 11
	roleDateEditor   uint32 = 12
	roleDialog       uint32 = 16
	roleFrame        uint32 = 23
	roleImage        uint32 = 27
	roleLabel        uint32 = 29
	roleList         uint32 = 31
	roleListItem     uint32 = 32
	roleMenu         uint32 = 33
	roleMenuBar      uint32 = 34
	roleMenuItem     uint32 = 35
	rolePageTab      uint32 = 37
	rolePageTabList  uint32 = 38
	rolePanel        uint32 = 39
	rolePasswordText uint32 = 40
	roleProgressBar  uint32 = 42
	roleButton       uint32 = 43
	roleRadioButton  uint32 = 44
	roleScrollBar    uint32 = 48
	roleScrollPane   uint32 = 49
	roleSeparator    uint32 = 50
	roleSlider       uint32 = 51
	roleTerminal     uint32 = 60
	roleText         uint32 = 61
	roleToggleButton uint32 = 62
	roleToolBar      uint32 = 63
	roleTree         uint32 = 65
	roleApplication  uint32 = 75
	roleEntry        uint32 = 79
	roleHeading      uint32 = 83
	roleLink         uint32 = 88
	roleTreeItem     uint32 = 91
	roleSwitch       uint32 = 130
)

// atspiRole maps AccessRole to AT-SPI2 role uint32. A grid is a panel: a
// table owes its clients the Table interface.
var atspiRole = [...]uint32{
	gui.AccessRoleNone:         roleInvalid,
	gui.AccessRoleButton:       roleButton,
	gui.AccessRoleCheckbox:     roleCheckBox,
	gui.AccessRoleColorWell:    roleColorChooser,
	gui.AccessRoleCombobox:     roleComboBox,
	gui.AccessRoleDateField:    roleDateEditor,
	gui.AccessRoleDialog:       roleDialog,
	gui.AccessRoleDisclosure:   roleToggleButton,
	gui.AccessRoleGrid:         rolePanel,
	gui.AccessRoleGridCell:     rolePanel,
	gui.AccessRoleGroup:        rolePanel,
	gui.AccessRoleHeading:      roleHeading,
	gui.AccessRoleImage:        roleImage,
	gui.AccessRoleLink:         roleLink,
	gui.AccessRoleList:         roleList,
	gui.AccessRoleListItem:     roleListItem,
	gui.AccessRoleMenu:         roleMenu,
	gui.AccessRoleMenuBar:      roleMenuBar,
	gui.AccessRoleMenuItem:     roleMenuItem,
	gui.AccessRoleProgressBar:  roleProgressBar,
	gui.AccessRoleRadioButton:  roleRadioButton,
	gui.AccessRoleRadioGroup:   rolePanel,
	gui.AccessRoleScrollArea:   roleScrollPane,
	gui.AccessRoleScrollBar:    roleScrollBar,
	gui.AccessRoleSlider:       roleSlider,
	gui.AccessRoleSplitter:     roleSeparator,
	gui.AccessRoleStaticText:   roleLabel,
	gui.AccessRoleSwitchToggle: roleSwitch,
	gui.AccessRoleTab:          rolePageTabList,
	gui.AccessRoleTabItem:      rolePageTab,
	gui.AccessRoleTextField:    roleEntry,
	gui.AccessRoleTextArea:     roleText,
	gui.AccessRoleToolbar:      roleToolBar,
	gui.AccessRoleTree:         roleTree,
	gui.AccessRoleTreeItem:     roleTreeItem,
	gui.AccessRoleToggleButton: roleToggleButton,
	gui.AccessRoleTerminal:     roleTerminal,
}

// roleNames are the names that go with the numbers.
var roleNames = map[uint32]string{
	roleInvalid:      "invalid",
	roleCheckBox:     "check box",
	roleColorChooser: "color chooser",
	roleComboBox:     "combo box",
	roleDateEditor:   "date editor",
	roleDialog:       "dialog",
	roleFrame:        "frame",
	roleImage:        "image",
	roleLabel:        "label",
	roleList:         "list",
	roleListItem:     "list item",
	roleMenu:         "menu",
	roleMenuBar:      "menu bar",
	roleMenuItem:     "menu item",
	rolePageTab:      "page tab",
	rolePageTabList:  "page tab list",
	rolePanel:        "panel",
	rolePasswordText: "password text",
	roleProgressBar:  "progress bar",
	roleButton:       "button",
	roleRadioButton:  "radio button",
	roleScrollBar:    "scroll bar",
	roleScrollPane:   "scroll pane",
	roleSeparator:    "separator",
	roleSlider:       "slider",
	roleTerminal:     "terminal",
	roleText:         "text",
	roleToggleButton: "toggle button",
	roleToolBar:      "tool bar",
	roleTree:         "tree",
	roleApplication:  "application",
	roleEntry:        "entry",
	roleHeading:      "heading",
	roleLink:         "link",
	roleTreeItem:     "tree item",
	roleSwitch:       "switch",
}
