package app.talaria.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

// Each agent has a face of its own, made from its id: a colour, a head, eyes, a mouth and what sits on top, picked by
// a hash, so the same agent looks the same everywhere. The web app makes it the same way (faceSvg in app.js): change
// one and change the other. Nothing is stored or fetched; it is drawn from a few numbers.
private val ink = Color(0xFF2B2620)
private val headColor = Color(0xFFFFF8EC)

/** FNV-1a over the UTF-16 units of the seed, as the web app does it. */
internal fun faceHash(seed: String): Long {
    var x = 0x811c9dc5L
    for (c in seed) { x = x xor c.code.toLong(); x = (x * 0x01000193L) and 0xFFFFFFFFL }
    return x
}

/** An agent's face, [size] across, read out as its name. */
@Composable
fun AgentAvatar(seed: String, name: String, size: Dp = 32.dp, modifier: Modifier = Modifier) {
    val x = remember(seed) { faceHash(seed.ifEmpty { "?" }) }
    Canvas(modifier.size(size).semantics { contentDescription = name.ifEmpty { "Agent" } }) { drawFace(x) }
}

private fun DrawScope.drawFace(x: Long) {
    val u = this.size.minDimension / 40f
    fun o(a: Float, b: Float) = Offset(a * u, b * u)
    val bg = Color.hsl((((x ushr 24) % 24) * 15).toFloat(), .58f, .66f) // 24 hues, 15 degrees apart
    val shape = ((x ushr 4) % 3).toInt(); val eyes = ((x ushr 8) % 5).toInt(); val mouth = ((x ushr 12) % 5).toInt()
    val top = ((x ushr 16) % 4).toInt(); val cheeks = ((x ushr 20) and 1L) == 1L
    val line = Stroke(width = 1.6f * u, cap = StrokeCap.Round)
    val thin = Stroke(width = 1.2f * u)
    fun rrect(l: Float, t: Float, w: Float, h: Float, r: Float, fill: Color, outline: Boolean) {
        drawRoundRect(fill, o(l, t), Size(w * u, h * u), CornerRadius(r * u))
        if (outline) drawRoundRect(ink, o(l, t), Size(w * u, h * u), CornerRadius(r * u), style = thin)
    }
    fun quad(sx: Float, sy: Float, cx: Float, cy: Float, ex: Float, ey: Float) { // a curve from s through c to e, all relative to s
        val p = Path().apply { moveTo(sx * u, sy * u); relativeQuadraticTo(cx * u, cy * u, ex * u, ey * u) }
        drawPath(p, ink, style = line)
    }
    drawCircle(bg, 20f * u, o(20f, 20f))
    if (top == 1 || top == 3) {
        drawLine(ink, o(20f, 12f), o(20f, 7.5f), 1.6f * u, StrokeCap.Round)
        drawCircle(headColor, 2f * u, o(20f, 6.5f)); drawCircle(ink, 2f * u, o(20f, 6.5f), style = thin)
    }
    if (top == 2 || top == 3) { rrect(7f, 17.5f, 4f, 7f, 1.5f, headColor, true); rrect(29f, 17.5f, 4f, 7f, 1.5f, headColor, true) }
    rrect(10f, 12f, 20f, 18f, listOf(4.5f, 9f, 2.5f)[shape], headColor, true)
    when (eyes) {
        0 -> { drawCircle(ink, 1.8f * u, o(16f, 20f)); drawCircle(ink, 1.8f * u, o(24f, 20f)) }
        1 -> { drawOval(ink, o(14.5f, 17.5f), Size(3f * u, 5f * u)); drawOval(ink, o(22.5f, 17.5f), Size(3f * u, 5f * u)) }
        2 -> { quad(14.5f, 21f, 1.5f, -2.2f, 3f, 0f); quad(22.5f, 21f, 1.5f, -2.2f, 3f, 0f) }
        3 -> { rrect(14.6f, 18.6f, 2.8f, 2.8f, .6f, ink, false); rrect(22.6f, 18.6f, 2.8f, 2.8f, .6f, ink, false) }
        else -> { rrect(13f, 18f, 14f, 4f, 2f, ink, false); drawCircle(bg, 1f * u, o(16.5f, 20f)); drawCircle(bg, 1f * u, o(23.5f, 20f)) }
    }
    when (mouth) {
        0 -> quad(17f, 25f, 3f, 2.6f, 6f, 0f)
        1 -> drawLine(ink, o(17.5f, 25.6f), o(22.5f, 25.6f), 1.6f * u, StrokeCap.Round)
        2 -> drawCircle(ink, 1.5f * u, o(20f, 25.6f))
        3 -> { rrect(16.5f, 24f, 7f, 3.2f, 1.2f, ink, false); drawLine(headColor, o(16.8f, 25.6f), o(23.2f, 25.6f), .8f * u) }
        else -> quad(18.5f, 25.2f, 1.5f, 1.6f, 3f, 0f)
    }
    if (cheeks) { drawCircle(bg.copy(alpha = .75f), 1.4f * u, o(13.6f, 24.2f)); drawCircle(bg.copy(alpha = .75f), 1.4f * u, o(26.4f, 24.2f)) }
}
