import AppKit
import UniformTypeIdentifiers

let output = URL(fileURLWithPath: CommandLine.arguments[1])
let sources = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
    .deletingLastPathComponent().appendingPathComponent("icons")

// Keep the four gaps open on the two smallest physical pixel grids.
func drawSmallIcon(_ context: CGContext, pixels: Int) {
    context.translateBy(x: 0, y: CGFloat(pixels))
    context.scaleBy(x: CGFloat(pixels) / 16, y: -CGFloat(pixels) / 16)
    context.setFillColor(red: 212/255, green: 242/255, blue: 106/255, alpha: 1)
    context.addPath(CGPath(roundedRect: CGRect(x: 1, y: 1, width: 14, height: 14),
                           cornerWidth: 3.25, cornerHeight: 3.25, transform: nil))
    context.fillPath()
    let tiny = pixels == 16
    context.setLineCap(tiny ? .butt : .round)
    context.setLineWidth(1)
    context.setStrokeColor(red: 26/255, green: 32/255, blue: 0, alpha: 1)
    let radius: CGFloat = tiny ? 4.5 : 4
    let pier: CGFloat = tiny ? 5.5 : 6
    let bottom: CGFloat = tiny ? 11 : 10.5
    let top: CGFloat = tiny ? 8 : 8.5
    let link: CGFloat = tiny ? 7 : 7.5
    context.move(to: CGPoint(x: 8 - radius, y: bottom))
    context.addArc(center: CGPoint(x: 8, y: 9), radius: radius,
                   startAngle: .pi, endAngle: 2 * .pi, clockwise: false)
    context.addLine(to: CGPoint(x: 8 + radius, y: bottom))
    context.strokePath()
    context.strokeLineSegments(between: [
        CGPoint(x: pier, y: top), CGPoint(x: pier, y: bottom),
        CGPoint(x: 16 - pier, y: top), CGPoint(x: 16 - pier, y: bottom),
        CGPoint(x: link, y: 10.5), CGPoint(x: 16 - link, y: 10.5),
    ])
}

func render(_ icon: NSImage, pixels: Int) -> NSBitmapImageRep {
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    let context = NSGraphicsContext(bitmapImageRep: bitmap)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = context
    if pixels <= 32 {
        drawSmallIcon(context.cgContext, pixels: pixels)
    } else {
        let side = CGFloat(pixels)
        let inset = side * 5 / 64
        icon.draw(in: NSRect(x: 0, y: 0, width: side, height: side).insetBy(dx: inset, dy: inset))
    }
    NSGraphicsContext.restoreGraphicsState()
    return bitmap
}

let icon = NSImage(contentsOf: sources.appendingPathComponent("FlitKin.svg"))!
let sizes = [16, 32, 128, 256, 512]
let destination = CGImageDestinationCreateWithURL(output as CFURL, UTType.icns.identifier as CFString,
                                                   sizes.count * 2, nil)!
for size in sizes {
    for scale in [1, 2] {
        let bitmap = render(icon, pixels: size * scale)
        let dpi = [kCGImagePropertyDPIWidth: 72 * scale, kCGImagePropertyDPIHeight: 72 * scale]
        CGImageDestinationAddImage(destination, bitmap.cgImage!, dpi as CFDictionary)
    }
}
guard CGImageDestinationFinalize(destination) else { fatalError("Cannot write FlitKin.icns") }

if CommandLine.arguments.count == 3 {
    let gui = URL(fileURLWithPath: CommandLine.arguments[2])
    let png = render(icon, pixels: 256).representation(using: .png, properties: [:])!
    try png.write(to: gui.appendingPathComponent("flitkin-desktop.png"))
}
