import ImageIO
import MarkdownUI
import RuntimeProtocol
import SwiftUI

// ImagePreview 在同一张图片上提供缩略图及可缩放的全屏预览。
struct ImagePreview: View {
    let source: String
    let alt: String
    let onOpen: (@MainActor () -> Void)?
    @State private var bitmap: UIImage?
    @State private var failed = false
    @State private var showsImage = false
    @State private var loadAttempt = 0

    nonisolated init(source: String, alt: String, onOpen: (@MainActor () -> Void)? = nil) {
        self.source = source
        self.alt = alt
        self.onOpen = onOpen
    }

    var body: some View {
        Group {
            if let bitmap {
                Button {
                    if let onOpen { onOpen() } else { showsImage = true }
                } label: {
                    Image(uiImage: bitmap).resizable().scaledToFit()
                        .frame(width: min(240, 160 * bitmap.size.width / bitmap.size.height),
                               height: min(160, 240 * bitmap.size.height / bitmap.size.width))
                        .clipShape(.rect(cornerRadius: 8))
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(alt)
                .accessibilityHint("全屏预览")
                .accessibilityIdentifier("preview-image")
                .fullScreenCover(isPresented: $showsImage) {
                    MessageImageGallery(images: [ImageContent(dataURL: source, alt: alt)], selection: 0, firstBitmap: bitmap)
                }
            } else if failed {
                Button("图片无法预览，点按重试", systemImage: "photo.badge.exclamationmark") { loadAttempt += 1 }
                    .font(.footnote).foregroundStyle(.secondary).accessibilityHint(alt)
            } else {
                ProgressView().controlSize(.small).accessibilityLabel("加载图片")
            }
        }
        .task(id: [source, String(loadAttempt)]) {
            bitmap = nil
            failed = false
            let loaded = await ImagePreviewLoader.load(source)
            if !Task.isCancelled {
                bitmap = loaded
                failed = loaded == nil
            }
        }
    }
}

// 全屏预览用系统分页；图片放大后暂停翻页。
struct MessageImageGallery: View {
    let images: [ImageContent]
    @State var selection: Int
    var firstBitmap: UIImage? = nil
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        ImageGalleryPages(images: images, selection: $selection, firstBitmap: firstBitmap)
            .background { Color.black.ignoresSafeArea() }
            .overlay(alignment: .topTrailing) {
                Button("关闭预览", systemImage: "xmark.circle.fill") { dismiss() }
                    .font(.title2).labelStyle(.iconOnly).foregroundStyle(.white)
                    .frame(width: 44, height: 44).contentShape(Rectangle()).padding(8)
            }
            .overlay(alignment: .bottom) {
                if images.count > 1 {
                    Text("\(selection + 1) / \(images.count)")
                        .font(.footnote.weight(.medium)).monospacedDigit().foregroundStyle(.white)
                        .padding(.horizontal, 14).padding(.vertical, 8).background(.black.opacity(0.68), in: Capsule())
                        .padding(.bottom, 8).accessibilityLabel("第 \(selection + 1) 张，共 \(images.count) 张")
                        .accessibilityIdentifier("gallery-page-indicator")
                        .accessibilityAdjustableAction { direction in
                            if direction == .increment { selection = min(selection + 1, images.count - 1) }
                            if direction == .decrement { selection = max(selection - 1, 0) }
                        }
                }
            }
            .preferredColorScheme(.dark)
    }
}

private struct ImageGalleryPages: UIViewControllerRepresentable {
    let images: [ImageContent]
    @Binding var selection: Int
    let firstBitmap: UIImage?

    func makeCoordinator() -> Coordinator { Coordinator(images: images, selection: $selection, firstBitmap: firstBitmap) }

    func makeUIViewController(context: Context) -> UIPageViewController {
        let pages = UIPageViewController(transitionStyle: .scroll, navigationOrientation: .horizontal)
        let coordinator = context.coordinator
        coordinator.pages = pages
        pages.dataSource = coordinator
        pages.delegate = coordinator
        pages.setViewControllers([coordinator.page(selection)], direction: .forward, animated: false)
        return pages
    }

    func updateUIViewController(_ pages: UIPageViewController, context: Context) {
        if (pages.viewControllers?.first as? ImagePageController)?.index != selection {
            context.coordinator.setPaging(true)
            pages.setViewControllers([context.coordinator.page(selection)], direction: .forward, animated: false)
        }
    }

    final class Coordinator: NSObject, UIPageViewControllerDataSource, UIPageViewControllerDelegate {
        let images: [ImageContent]
        let selection: Binding<Int>
        let firstBitmap: UIImage?
        weak var pages: UIPageViewController?

        init(images: [ImageContent], selection: Binding<Int>, firstBitmap: UIImage?) {
            self.images = images; self.selection = selection; self.firstBitmap = firstBitmap
        }

        func page(_ index: Int) -> ImagePageController {
            ImagePageController(index: index, root: GalleryImagePage(image: images[index], bitmap: index == 0 ? firstBitmap : nil) { [weak self] zoomed in
                if self?.selection.wrappedValue == index { self?.setPaging(!zoomed) }
            })
        }

        func setPaging(_ enabled: Bool) {
            pages?.view.subviews.compactMap { $0 as? UIScrollView }.first?.isScrollEnabled = enabled
        }

        func pageViewController(_ pages: UIPageViewController, viewControllerBefore controller: UIViewController) -> UIViewController? {
            guard let index = (controller as? ImagePageController)?.index, index > 0 else { return nil }
            return page(index - 1)
        }

        func pageViewController(_ pages: UIPageViewController, viewControllerAfter controller: UIViewController) -> UIViewController? {
            guard let index = (controller as? ImagePageController)?.index, index < images.count - 1 else { return nil }
            return page(index + 1)
        }

        func pageViewController(_ pages: UIPageViewController, didFinishAnimating finished: Bool,
                                previousViewControllers: [UIViewController], transitionCompleted completed: Bool) {
            if completed, let index = (pages.viewControllers?.first as? ImagePageController)?.index {
                selection.wrappedValue = index
            }
        }
    }
}

private final class ImagePageController: UIHostingController<GalleryImagePage> {
    let index: Int
    init(index: Int, root: GalleryImagePage) {
        self.index = index
        super.init(rootView: root)
        view.backgroundColor = .clear
    }
    @MainActor required dynamic init?(coder: NSCoder) { nil }
}

private struct GalleryImagePage: View {
    let image: ImageContent
    @State var bitmap: UIImage?
    let onZoom: (Bool) -> Void
    @State private var failed = false
    @State private var loadAttempt = 0

    var body: some View {
        Group {
            if let bitmap {
                ZoomableGalleryImage(bitmap: bitmap, alt: image.alt ?? "消息图片", onZoom: onZoom)
            } else if failed {
                VStack(spacing: 12) {
                    Label("图片无法预览", systemImage: "photo.badge.exclamationmark")
                    Button("重试") { loadAttempt += 1 }.buttonStyle(.bordered)
                }.foregroundStyle(.white)
            } else { ProgressView().tint(.white) }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .overlay(alignment: .topLeading) {
            if let bitmap {
                ShareLink(item: Image(uiImage: bitmap), preview: SharePreview(image.alt ?? "消息图片", image: Image(uiImage: bitmap))) {
                    Image(systemName: "square.and.arrow.up").font(.title3).foregroundStyle(.white)
                        .frame(width: 44, height: 44).contentShape(Rectangle())
                }.accessibilityLabel("分享或存储图片").padding(8)
            }
        }
        .task(id: loadAttempt) {
            guard bitmap == nil else { return }
            failed = false
            let loaded = await ImagePreviewLoader.load(image.dataURL)
            if !Task.isCancelled { bitmap = loaded; failed = loaded == nil }
        }
    }
}

private struct ZoomableGalleryImage: UIViewRepresentable {
    let bitmap: UIImage
    let alt: String
    let onZoom: (Bool) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(onZoom: onZoom) }

    func makeUIView(context: Context) -> UIScrollView {
        let scroll = UIScrollView()
        scroll.maximumZoomScale = 4
        scroll.showsHorizontalScrollIndicator = false
        scroll.showsVerticalScrollIndicator = false
        scroll.contentInsetAdjustmentBehavior = .never
        scroll.delegate = context.coordinator
        let image = UIImageView(image: bitmap)
        image.contentMode = .scaleAspectFit
        image.isAccessibilityElement = true
        image.accessibilityLabel = alt
        image.accessibilityIdentifier = "fullscreen-image"
        image.translatesAutoresizingMaskIntoConstraints = false
        scroll.addSubview(image)
        NSLayoutConstraint.activate([
            image.leadingAnchor.constraint(equalTo: scroll.contentLayoutGuide.leadingAnchor),
            image.trailingAnchor.constraint(equalTo: scroll.contentLayoutGuide.trailingAnchor),
            image.topAnchor.constraint(equalTo: scroll.contentLayoutGuide.topAnchor),
            image.bottomAnchor.constraint(equalTo: scroll.contentLayoutGuide.bottomAnchor),
            image.widthAnchor.constraint(equalTo: scroll.frameLayoutGuide.widthAnchor),
            image.heightAnchor.constraint(equalTo: scroll.frameLayoutGuide.heightAnchor),
        ])
        context.coordinator.image = image
        scroll.panGestureRecognizer.isEnabled = false
        let doubleTap = UITapGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.toggleZoom(_:)))
        doubleTap.numberOfTapsRequired = 2
        scroll.addGestureRecognizer(doubleTap)
        return scroll
    }

    func updateUIView(_ view: UIScrollView, context: Context) {}

    final class Coordinator: NSObject, UIScrollViewDelegate {
        weak var image: UIImageView?
        let onZoom: (Bool) -> Void
        init(onZoom: @escaping (Bool) -> Void) { self.onZoom = onZoom }
        func viewForZooming(in scrollView: UIScrollView) -> UIView? { image }
        func scrollViewDidZoom(_ scrollView: UIScrollView) {
            let zoomed = scrollView.zoomScale > 1.001
            if zoomed != scrollView.panGestureRecognizer.isEnabled {
                scrollView.panGestureRecognizer.isEnabled = zoomed
                onZoom(zoomed)
            }
        }
        @objc func toggleZoom(_ tap: UITapGestureRecognizer) {
            guard let scroll = tap.view as? UIScrollView, let image else { return }
            if scroll.zoomScale > 1.001 { scroll.setZoomScale(1, animated: true) }
            else {
                let center = tap.location(in: image)
                let size = CGSize(width: scroll.bounds.width / 2, height: scroll.bounds.height / 2)
                scroll.zoom(to: CGRect(x: center.x - size.width / 2, y: center.y - size.height / 2, width: size.width, height: size.height), animated: true)
            }
        }
    }
}

// MarkdownPreviewImages 将独立图片段交给与消息附件相同的预览。
struct MarkdownPreviewImages: ImageProvider {
    nonisolated func makeImage(url: URL?) -> some View {
        ImagePreview(source: url?.absoluteString ?? "", alt: "Markdown 图片")
    }
}

enum ImagePreviewLoader {
    static func load(_ source: String, maxPixelSize: Int = 2_400) async -> UIImage? {
        // 1. 仅加载内联图片或无凭据的 HTTPS 图片；不向图片站点发送服务器令牌。
        let maxBytes = 15 * 1024 * 1024
        let data: Data
        if source.lowercased().hasPrefix("data:image/"), let marker = source.range(of: ";base64,", options: .caseInsensitive),
           source[marker.upperBound...].utf8.count <= maxBytes * 4 / 3 + 4,
           let decoded = Data(base64Encoded: String(source[marker.upperBound...])) {
            data = decoded
        } else if let url = URL(string: source), url.scheme?.lowercased() == "https", url.user == nil, url.password == nil {
            let configuration = URLSessionConfiguration.ephemeral
            configuration.httpShouldSetCookies = false
            configuration.urlCredentialStorage = nil
            let session = URLSession(configuration: configuration)
            defer { session.finishTasksAndInvalidate() }
            guard let (bytes, response) = try? await session.bytes(from: url),
                  let http = response as? HTTPURLResponse, (200..<300).contains(http.statusCode),
                  response.url?.scheme == "https", response.expectedContentLength <= maxBytes else { return nil }
            var received = Data()
            do {
                for try await byte in bytes {
                    if received.count == maxBytes { return nil }
                    received.append(byte)
                }
            } catch { return nil }
            data = received
        } else { return nil }
        // 2. 解码时限制像素尺寸，预览和缩略图共享结果。
        guard let image = CGImageSourceCreateWithData(data as CFData, nil),
              let bitmap = CGImageSourceCreateThumbnailAtIndex(image, 0, [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceThumbnailMaxPixelSize: maxPixelSize
              ] as CFDictionary) else { return nil }
        return UIImage(cgImage: bitmap)
    }
}
