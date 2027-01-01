package com.flitkin.bridge

import androidx.annotation.PluralsRes
import androidx.annotation.StringRes

internal fun interface UiMessage {
    fun render(): String
}

private fun Array<out Any>.resolved() = Array(size) { i ->
    val arg = this[i]
    if (arg is UiMessage) arg.render() else arg
}

internal class StringMessage(@param:StringRes val id: Int, val args: Array<out Any>) : UiMessage {
    override fun render() = if (args.isEmpty()) tr(id) else tr(id, *args.resolved())
}

internal fun msg(@StringRes id: Int, vararg args: Any): UiMessage = StringMessage(id, args)

internal fun countMessage(@PluralsRes id: Int, count: Number, vararg args: Any) = UiMessage {
    qty(id, count, *args.resolved())
}
