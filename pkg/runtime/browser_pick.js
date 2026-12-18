(x, y) => {
  // 1. 从顶层文档逐层命中开放组件与同源框架。
  if (window.top !== window) return { error: "subframe" }
  let root = document
  let element = root.elementFromPoint(x, y)
  if (!element) return { error: "not_found" }
  const hosts = []
  let offsetX = 0
  let offsetY = 0
  for (;;) {
    const frame = element.localName === "iframe" ? element.contentDocument : null
    const nested = frame || element.shadowRoot
    if (!nested) break
    const rect = frame && element.getBoundingClientRect()
    const left = rect ? rect.left + element.clientLeft : 0
    const top = rect ? rect.top + element.clientTop : 0
    const hit = nested.elementFromPoint(x - left, y - top)
    if (!hit || hit === element || hit.getRootNode() !== nested) break
    hosts.push({ root, element })
    root = nested
    element = hit
    offsetX += left
    offsetY += top
    x -= left
    y -= top
  }

  // 2. 从命中元素开始向上组合路径，优先采用唯一的定位属性。
  const attribute = (node, name) => {
    const value = node.getAttribute(name)
    if (value === null) return ""
    if (name === "href") {
      const base = URL.parse(node.ownerDocument.baseURI)
      if (base) base.username = base.password = ""
      const link = URL.parse(value, base?.href)
      if (link?.username || link?.password) return ""
    }
    const escaped = value.replace(
      /["\\\n\r\f]/g,
      (c) => `\\${c.codePointAt(0).toString(16)} `,
    )
    return `[${name}="${escaped}"]`
  }
  const utility = /^(?:flex|inline-flex|grid|inline-grid|items|justify|[pm][xytrblse]?|(?:min-|max-)?[wh]|size|text|bg|border|rounded|shrink|grow|gap|font|leading|tracking|shadow|ring|outline|opacity|whitespace|transition|select|cursor|overflow|pointer-events)(?:-|$)/
  const segment = (node) => {
    const id = node.id ? `#${CSS.escape(node.id)}` : ""
    const tag = CSS.escape(node.localName)
    if (id || node.hasAttribute("data-testid")) return tag + id
    const classes = Array.from(node.classList)
      .filter((name) => !/[:/\[]/.test(name) && !utility.test(name))
      .slice(0, 2)
      .map((name) => `.${CSS.escape(name)}`)
    return tag + classes.join("")
  }
  const attrs = ["type", "name", "role", "aria-label", "data-testid", "href"]
  const getSelector = (root, element) => {
    const last =
      segment(element) + attrs.map((name) => attribute(element, name)).join("")
    let selector = last
    let path = last
    let node = element
    for (let depth = 1; node && depth <= 8 && path.length <= 1024; depth++) {
      const matches = root.querySelectorAll(path)
      if (matches.length === 1 && matches[0] === element) {
        selector = path
        break
      }
      node = node.parentElement
      if (!node) break
      const anchor = [
        node.id && `#${CSS.escape(node.id)}`,
        attribute(node, "data-testid"),
      ].find((key) => key && root.querySelectorAll(key).length === 1)
      path = `${anchor || segment(node)} > ${path}`
    }
    return selector
  }
  const selector = [
    ...hosts.map(({ root, element }) => {
      const id = element.id && `#${CSS.escape(element.id)}`
      if (root === document && id && root.querySelectorAll(id).length === 1) return id
      return getSelector(root, element)
    }),
    getSelector(root, element),
  ].join(" >>> ")

  // 3. 从开发构建的调试信息提取最内层四个业务组件。
  const key = Object.getOwnPropertyNames(element).find((name) =>
    name.startsWith("__reactFiber$"),
  )
  const framework = new Set([
    "Provider",
    "Consumer",
    "Router",
    "Routes",
    "Route",
    "Suspense",
    "Fragment",
    "StrictMode",
    "Outlet",
    "BrowserRouter",
    "HashRouter",
    "MemoryRouter",
    "RouterProvider",
    "DataRoutes",
    "RenderedRoute",
    "RenderErrorBoundary",
  ])
  const components = []
  for (
    let owner = element[key]?._debugOwner;
    owner && components.length < 4;
    owner = owner._debugOwner
  ) {
    const name = owner.type?.displayName || owner.type?.name
    if (!name || framework.has(name) || /\.(Provider|Consumer)$/.test(name))
      continue
    if (components[0] !== name) components.unshift(name)
  }

  // 4. 提取可见文字和视口位置，页面地址不含登录凭据。
  const url = new URL(location.href)
  url.username = url.password = ""
  const rect = element.getBoundingClientRect()
  const controls =
    'input, textarea, select, [contenteditable]:not([contenteditable="false"])'
  let text = ""
  if (!element.closest(controls)) {
    if (!element.querySelector(controls)) text = element.innerText || ""
    else {
      const walker = element.ownerDocument.createTreeWalker(element, NodeFilter.SHOW_TEXT)
      const range = element.ownerDocument.createRange()
      let lineBottom
      for (
        let node = walker.nextNode();
        node && text.length < 1000;
        node = walker.nextNode()
      ) {
        const parent = node.parentElement
        if (
          parent.closest(controls) ||
          !parent.checkVisibility({ visibilityProperty: true })
        )
          continue
        range.selectNodeContents(node)
        const lines = range.getClientRects()
        if (!lines.length) continue
        if (lineBottom !== undefined && lines[0].top >= lineBottom) text += "\n"
        text += node.data
        lineBottom = lines[lines.length - 1].bottom
      }
    }
  }
  return {
    url: url.href,
    title: document.title,
    selector,
    ...(components.length && { component: components.join(" > ") }),
    text: Array.from(text).slice(0, 500).join(""),
    rect: { x: rect.x + offsetX, y: rect.y + offsetY, width: rect.width, height: rect.height },
    viewport_width: innerWidth,
    viewport_height: innerHeight,
  }
}
