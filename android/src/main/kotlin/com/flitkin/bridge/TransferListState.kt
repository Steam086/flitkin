package com.flitkin.bridge

import android.util.LruCache
import androidx.compose.runtime.*
import androidx.compose.runtime.retain.retain
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.flow.Flow

internal data class ListSnapshot<T>(val rows: List<T>?)

@Composable
internal fun <T> Flow<List<T>?>.collectRows(active: Boolean = true): State<ListSnapshot<T>?> {
    val result = retain { mutableStateOf<ListSnapshot<T>?>(null) }
    if (active) {
        val lifecycle = LocalLifecycleOwner.current.lifecycle
        LaunchedEffect(this, lifecycle) {
            lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
                collect { result.value = ListSnapshot(it) }
            }
        }
    }
    return result
}

internal class ReceiptChecks : LruCache<TransferRecord, MutableState<Boolean>>(128) {
    override fun create(key: TransferRecord) = mutableStateOf(false)
}

internal val LocalReceiptChecks = staticCompositionLocalOf<ReceiptChecks> { error("Missing receipt checks") }
