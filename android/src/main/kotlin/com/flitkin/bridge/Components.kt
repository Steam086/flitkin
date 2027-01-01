package com.flitkin.bridge

// Android persists these component names for launchers, shares and Quick Settings.
class Main : HomeActivity()
class QuickShortcut : QuickInput()
class ShareActivity : ReceiveShareActivity()
class BridgeTile : BridgeTileService()
class ClipboardTile : ClipboardTileService()
