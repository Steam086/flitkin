package com.flitkin.bridge

import android.os.Build
import android.widget.Toast
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp

@Composable
internal fun FileDetailsDialog(
    name: String, source: String, facts: String, unavailable: String?, open: (FileAction) -> Unit, close: () -> Unit
) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    BridgeSheet(onDismiss = close) {
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
                .padding(horizontal = 22.dp).padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            TaskSheetHeader(tr(R.string.file_details), close)
            Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(tr(R.string.file_name), style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                    SelectionContainer { Text(name, style = MaterialTheme.typography.titleMedium) }
                    HorizontalDivider(Modifier.padding(vertical = 4.dp), color = colors.outlineVariant)
                    Text(source, style = MaterialTheme.typography.bodyMedium)
                    Text(facts, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
            }
            if (unavailable != null) {
                Text(unavailable, style = MaterialTheme.typography.bodyMedium, color = colors.error)
            } else {
                Button(onClick = { open(FileAction.Open) }, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                    Text(tr(R.string.open_file))
                }
                FilledTonalButton(onClick = { open(FileAction.Choose) },
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                    Text(tr(R.string.open_with))
                }
            }
            OutlinedButton(
                onClick = {
                    if (context.copyPrivateText(tr(R.string.file_name), name) && Build.VERSION.SDK_INT < 33)
                        Toast.makeText(context, tr(R.string.filename_copied), Toast.LENGTH_SHORT).show()
                },
                modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
            ) { Text(tr(R.string.copy_filename)) }
        }
    }
}
