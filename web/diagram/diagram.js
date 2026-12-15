// One isolated document per diagram. Both the sandboxed web frame and the local
// Android WebView receive plain source and return only their height through a
// private port. A failed draw leaves the host's searchable source in place.
window.addEventListener("message", async ({ data, ports }) => {
  const port = ports[0];
  if (!port || typeof data !== "string") return;
  try {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      theme: "base",
      look: "classic",
      flowchart: { wrappingWidth: 180, padding: 12, rankSpacing: 40, subGraphTitleMargin: { top: 8, bottom: 8 } },
      themeVariables: {
        darkMode: true, fontFamily: "system-ui, sans-serif", fontSize: "15px",
        background: "#181825", primaryColor: "#313244", primaryTextColor: "#cdd6f4",
        primaryBorderColor: "#b4befe", lineColor: "#89dceb",
        clusterBkg: "#1e1e2e", clusterBorder: "#585b70", titleColor: "#cdd6f4",
        edgeLabelBackground: "#181825",
      },
    });
    const { svg } = await mermaid.render("diagram", data);
    const main = document.querySelector("main");
    // The only markup here is Mermaid's strict-mode output. Do not bind
    // diagram events or activate links from the conversation.
    main.innerHTML = svg;
    main.querySelectorAll("a").forEach(link => link.replaceWith(...link.childNodes));
    const drawing = main.querySelector("svg");
    const width = drawing.viewBox.baseVal.width;
    if (!width) throw new Error("Missing diagram dimensions");
    drawing.style.maxWidth = "none";
    const fit = () => {
      const wide = width > main.clientWidth;
      main.classList.toggle("zoomable", wide);
      if (!wide) main.classList.remove("zoomed");
      const zoomed = main.classList.contains("zoomed");
      drawing.style.width = (zoomed ? width : Math.min(main.clientWidth, width)) + "px";
      if (wide) {
        main.tabIndex = 0;
        main.setAttribute("role", "button");
        main.setAttribute("aria-label", zoomed ? "Fit diagram" : "Enlarge diagram");
      } else {
        main.removeAttribute("tabindex");
        main.removeAttribute("role");
        main.removeAttribute("aria-label");
      }
      const height = Math.ceil(main.getBoundingClientRect().height);
      if (height > 0) port.postMessage(String(height));
    };
    main.onclick = () => {
      main.classList.toggle("zoomed");
      fit();
    };
    main.onkeydown = event => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        main.click();
      }
    };
    new ResizeObserver(fit).observe(main);
  } catch {
    port.postMessage("error");
  }
}, { once: true });
