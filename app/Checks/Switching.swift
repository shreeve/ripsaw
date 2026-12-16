// Native smoke test for a 1240 x 792 pt Light window with three configured,
// running pools in shared mode. Captures this window alone, in memory.
import AppKit
import ScreenCaptureKit

private final class Frames: NSObject, SCStreamOutput, @unchecked Sendable {
    // Only access these counters on the sample queue.
    var count = 0
    var missing = 0
    var sequence: [Int] = []

    func stream(_ stream:SCStream, didOutputSampleBuffer sample:CMSampleBuffer, of type:SCStreamOutputType) {
        guard sample.isValid, let image = sample.imageBuffer,
              let entries = CMSampleBufferGetSampleAttachmentsArray(sample,createIfNecessary:false) as? [[SCStreamFrameInfo:Any]],
              let status = entries.first?[.status] as? Int, status == SCFrameStatus.complete.rawValue,
              CVPixelBufferGetWidth(image) == 620, CVPixelBufferGetHeight(image) == 396 else { return }
        CVPixelBufferLockBaseAddress(image,.readOnly)
        defer { CVPixelBufferUnlockBaseAddress(image,.readOnly) }
        guard let pixels = CVPixelBufferGetBaseAddress(image)?.assumingMemoryBound(to:UInt8.self) else { return }
        let stride = CVPixelBufferGetBytesPerRow(image)
        func ink(_ x:Int, _ y:Int, _ w:Int, _ h:Int, blue:Bool = false) -> Int {
            var n = 0
            for row in y..<y+h {
                for col in x..<x+w {
                    let i = row*stride + col*4
                    if blue ? Int(pixels[i]) - Int(pixels[i+2]) > 75 : pixels[i+2] < 165 { n += 1 }
                }
            }
            return n
        }
        count += 1
        // CPU heading, machine title, workload heading and disk title.
        if ink(11,45,45,15) < 3 || ink(459,45,38,13) < 3 ||
           ink(11,190,36,14) < 3 || ink(459,135,40,12) < 3 { missing += 1 }
        let selected = (1...3).filter { ink(187 + 50*$0,10,13,14,blue:true) > 1 }
        if let slot = selected.first, sequence.last != slot { sequence.append(slot) }
    }
}

@main struct SwitchingCheck {
    @MainActor static func main() async throws {
        _ = NSApplication.shared
        guard CommandLine.arguments.count == 2, let pid = Int32(CommandLine.arguments[1]),
              let app = NSRunningApplication(processIdentifier:pid), app.bundleIdentifier == "com.shreeve.ripsaw" else {
            print("Pass the PID of the Ripsaw test instance.")
            exit(2)
        }
        func select(_ index:Int) {
            guard !app.isTerminated else { exit(2) }
            for down in [true,false] {
                let key = CGEvent(keyboardEventSource:nil,virtualKey:UInt16(17+index),keyDown:down)
                key?.flags = .maskCommand
                key?.postToPid(pid)
            }
        }
        let content = try await SCShareableContent.excludingDesktopWindows(true,onScreenWindowsOnly:true)
        guard let window = content.windows.first(where:{
            $0.owningApplication?.processID == pid && $0.frame.size == CGSize(width:1240,height:792)
        }) else { print("Expected the default window size."); exit(2) }
        let config = SCStreamConfiguration()
        config.width = 620
        config.height = 396
        config.showsCursor = false
        config.ignoreShadowsSingleWindow = true
        config.minimumFrameInterval = CMTime(value:1,timescale:60)
        config.pixelFormat = kCVPixelFormatType_32BGRA
        let sink = Frames()
        let queue = DispatchQueue(label:"Ripsaw.frame-check")
        let stream = SCStream(filter:SCContentFilter(desktopIndependentWindow:window),configuration:config,delegate:nil)
        try stream.addStreamOutput(sink,type:.screen,sampleHandlerQueue:queue)
        select(3)
        try await Task.sleep(for:.seconds(1))
        try await stream.startCapture()
        try await Task.sleep(for:.milliseconds(800))
        var expected = [3]
        for (delay,keys) in [(750,[1,2,3]),(170,[1,2,3,1,2,3,2,1,3,2,1,3]),
                             (80,[1,2,3,1,2,3,1,2,3,1,2,3]),(650,[2,3,1])] {
            for key in keys {
                select(key)
                expected.append(key)
                try await Task.sleep(for:.milliseconds(delay))
            }
        }
        try await stream.stopCapture()
        let (n,missing,seen) = queue.sync { (sink.count,sink.missing,sink.sequence) }
        print("\(n) frames, \(missing) incomplete, \(max(0,seen.count-1)) transitions. Order matches: \(seen == expected)")
        if n < 30 || missing > 0 || seen != expected { exit(1) }
    }
}
