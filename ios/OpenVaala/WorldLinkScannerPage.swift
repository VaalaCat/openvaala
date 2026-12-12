import AVFoundation
import CoreImage
import ImageIO
import PhotosUI
import SwiftUI
import Vision
import VisionKit

// WorldLinkScannerPage 交付二维码、照片或剪贴板中的一条远程链接。
struct WorldLinkScannerPage: View {
    let onImport: (String) -> Void
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var unavailable: String?
    @State private var canScan = false
    @State private var showSettings = false
    @State private var delivered = false
    @State private var photo: PhotosPickerItem?
    @State private var photoError = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 20) {
                    if let unavailable {
                        VStack(spacing: 10) {
                            Image(systemName: "qrcode.viewfinder").font(.system(size: 30, weight: .light))
                            Text(unavailable).font(.headline).accessibilityIdentifier("world-scanner-unavailable")
                            Text("仍然可以从照片或剪贴板导入远程访问链接。")
                                .font(.subheadline).foregroundStyle(.secondary)
                        }
                        .multilineTextAlignment(.center)
                        .frame(maxWidth: .infinity).padding(20)
                        .background(.thinMaterial, in: .rect(cornerRadius: 16))
                        .overlay { RoundedRectangle(cornerRadius: 16).strokeBorder(AppTheme.hairline, lineWidth: 0.5) }
                    } else if canScan, scenePhase == .active {
                        Camera(onScan: deliver, onUnavailable: {
                            canScan = false; unavailable = "相机暂时不可用"; showSettings = true
                        })
                        .frame(minHeight: 210, idealHeight: 290)
                        .clipShape(.rect(cornerRadius: 16))
                        Text("将二维码放入取景范围").font(.subheadline).foregroundStyle(.secondary)
                    } else {
                        ProgressView().padding(24)
                    }
                    VStack(spacing: 0) {
                        PhotosPicker(selection: $photo, matching: .images) {
                            Label("从照片选择", systemImage: "photo.on.rectangle")
                                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(Rectangle())
                        }.buttonStyle(.plain).accessibilityIdentifier("world-scanner-photo")
                        Divider()
                        Self.pasteRow(id: "world-scanner-paste", onPaste: deliver)
                        if showSettings {
                            Divider()
                            Button {
                                if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
                            } label: {
                                Label("前往设置", systemImage: "gearshape")
                                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(Rectangle())
                            }.buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal, 16).padding(.vertical, 4)
                    .background(Color(uiColor: .secondarySystemGroupedBackground), in: .rect(cornerRadius: 16))
                    if photoError { Label("未找到二维码，请重新选图。", systemImage: "exclamationmark.circle").foregroundStyle(.red).font(.footnote) }
                }.padding(AppTheme.contentInset)
            }
            .background(AppTheme.sheet.ignoresSafeArea())
            .navigationTitle("扫描二维码").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } } }
        }
        .tint(.primary)
        .presentationDetents([.medium, .large]).presentationBackground(AppTheme.sheet)
        .task(id: scenePhase) { if scenePhase == .active { await checkCamera() } }
        .task(id: photo) {
            guard let selected = photo else { return }
            let text = await Self.readQRCode(selected)
            guard !Task.isCancelled else { return }
            photo = nil
            if let text { deliver(text) } else { photoError = true }
        }
    }

    // 展示原生粘贴控件，只在用户操作后接收文字。
    static func pasteRow(id: String, onPaste: @escaping (String) -> Void) -> some View {
        HStack(spacing: 12) {
            Label("粘贴远程链接", systemImage: "link")
                .accessibilityHidden(true)
            Spacer(minLength: 0)
            PasteButton(payloadType: String.self) { values in
                if let value = values.first { onPaste(value) }
            }
            .labelStyle(.iconOnly)
            .tint(Color(uiColor: .darkGray).opacity(0.85))
            .buttonBorderShape(.capsule)
            .controlSize(.small)
            .accessibilityLabel("粘贴远程链接").accessibilityIdentifier(id)
            .frame(minWidth: 44, minHeight: 44)
        }.frame(minHeight: 44)
    }

    // 从用户选中的图片读取第一个二维码。
    static func readQRCode(_ item: PhotosPickerItem) async -> String? {
        // 1. 只读取所选图片，Vision 使用图像文件中的方向信息。
        guard let bytes = try? await item.loadTransferable(type: Data.self), !Task.isCancelled else { return nil }
        return await Task.detached(priority: .userInitiated) {
            let request = VNDetectBarcodesRequest()
            request.symbologies = [.qr]
            guard let source = CGImageSourceCreateWithData(bytes as CFData, nil),
                  let image = CGImageSourceCreateImageAtIndex(source, 0, nil) else { return nil as String? }
            let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
            let rotation = properties?[kCGImagePropertyOrientation] as? UInt32 ?? 1
            let orientation = CGImagePropertyOrientation(rawValue: rotation) ?? .up
            do {
                try VNImageRequestHandler(cgImage: image, orientation: orientation).perform([request])
                return request.results?.compactMap(\.payloadStringValue).first { !$0.isEmpty }
            } catch {
                #if targetEnvironment(simulator)
                // 2. Vision 无法在模拟器执行时，用系统二维码识别读取同一张图。
                let context = CIContext(options: [.useSoftwareRenderer: true])
                let detector = CIDetector(ofType: CIDetectorTypeQRCode, context: context, options: [CIDetectorAccuracy: CIDetectorAccuracyHigh])
                let oriented = CIImage(cgImage: image).oriented(orientation)
                return detector?.features(in: oriented).compactMap { ($0 as? CIQRCodeFeature)?.messageString }.first { !$0.isEmpty }
                #else
                return nil
                #endif
            }
        }.value
    }

    private func deliver(_ text: String) {
        // 1. 一个扫码页面只向编辑器交付一次。
        guard !delivered else { return }
        delivered = true
        canScan = false
        onImport(text)
        dismiss()
    }

    private func checkCamera() async {
        // 1. 只有进入扫码页才查看或申请相机权限。
        var authorization = AVCaptureDevice.authorizationStatus(for: .video)
        #if !targetEnvironment(simulator)
        if authorization == .notDetermined {
            _ = await AVCaptureDevice.requestAccess(for: .video)
            authorization = AVCaptureDevice.authorizationStatus(for: .video)
        }
        #endif
        guard !Task.isCancelled else { return }
        canScan = false
        showSettings = false
        switch authorization {
        case .denied: unavailable = "未允许访问相机"; showSettings = true
        case .restricted: unavailable = "此设备限制访问相机"; showSettings = true
        default:
            guard DataScannerViewController.isSupported else {
                #if targetEnvironment(simulator)
                unavailable = "模拟器没有可用相机"
                #else
                unavailable = "此设备不支持相机扫码"
                #endif
                showSettings = true
                return
            }
            guard authorization == .authorized, DataScannerViewController.isAvailable else {
                unavailable = "相机暂时不可用"; showSettings = true; return
            }
            unavailable = nil
            canScan = true
        }
    }

    private struct Camera: UIViewControllerRepresentable {
        let onScan: (String) -> Void
        let onUnavailable: () -> Void

        func makeCoordinator() -> Coordinator { Coordinator(onScan: onScan, onUnavailable: onUnavailable) }

        func makeUIViewController(context: Context) -> DataScannerViewController {
            let controller = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])],
                qualityLevel: .balanced, recognizesMultipleItems: false, isHighlightingEnabled: true)
            controller.delegate = context.coordinator
            return controller
        }

        func updateUIViewController(_ controller: DataScannerViewController, context: Context) {
            guard !controller.isScanning else { return }
            do { try controller.startScanning() }
            catch { Task { @MainActor in onUnavailable() } }
        }

        static func dismantleUIViewController(_ controller: DataScannerViewController, coordinator: Coordinator) {
            controller.stopScanning()
        }

        final class Coordinator: NSObject, DataScannerViewControllerDelegate {
            let onScan: (String) -> Void
            let onUnavailable: () -> Void

            init(onScan: @escaping (String) -> Void, onUnavailable: @escaping () -> Void) {
                self.onScan = onScan; self.onUnavailable = onUnavailable
            }

            func dataScanner(_ scanner: DataScannerViewController, didAdd addedItems: [RecognizedItem], allItems: [RecognizedItem]) {
                for case .barcode(let barcode) in addedItems {
                    if let text = barcode.payloadStringValue, !text.isEmpty {
                        scanner.stopScanning()
                        onScan(text)
                        return
                    }
                }
            }

            func dataScanner(_ scanner: DataScannerViewController, becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) {
                onUnavailable()
            }
        }
    }
}
