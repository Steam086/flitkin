package com.flitkin.bridge

import androidx.annotation.DrawableRes
import androidx.annotation.StringRes

internal enum class DeviceIcon(
    val id: String?,
    @param:StringRes private val labelId: Int,
    @param:DrawableRes val drawable: Int
) {
    DEFAULT(null, R.string.device_icon_default, R.drawable.ic_devices),
    LAPTOP("laptop", R.string.device_icon_laptop, R.drawable.ic_computer),
    WORKSTATION("workstation", R.string.device_icon_workstation, R.drawable.ic_workstation),
    LINUX("linux", R.string.device_icon_linux, R.drawable.ic_linux),
    MAC("mac", R.string.device_icon_mac, R.drawable.ic_mac),
    ANDROID("android", R.string.device_icon_android, R.drawable.ic_android),
    WINDOWS("windows", R.string.device_icon_windows, R.drawable.ic_windows),
    SERVER("server", R.string.device_icon_server, R.drawable.ic_server),
    MINI_PC("mini-pc", R.string.device_icon_mini_pc, R.drawable.ic_mini_pc);

    val label get() = tr(labelId)

    @DrawableRes fun resolve(mobile: Boolean) = when {
        this != DEFAULT -> drawable
        mobile -> R.drawable.ic_phone
        else -> R.drawable.ic_computer
    }

    companion object {
        fun fromId(id: String?) = entries.find { it.id == id } ?: DEFAULT
    }
}
