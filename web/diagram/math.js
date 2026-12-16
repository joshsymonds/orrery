// Same private message port as diagrams. Only dimensions leave this document.
window.addEventListener("message", async ({ data, ports }) => {
  const port = ports[0];
  if (!port || typeof data !== "string") return;
  try {
    const inline = location.hash === "#inline";
    const main = document.querySelector("main");
    main.classList.toggle("inline", inline);
    katex.render(data, main, { displayMode: !inline, trust: false, throwOnError: true, maxSize: 20 });
    await document.fonts.ready;
    const expression = main.firstElementChild;
    const resize = () => {
      const height = Math.ceil(main.getBoundingClientRect().height);
      const width = Math.ceil(expression.getBoundingClientRect().width) + 2;
      if (height && width) port.postMessage(inline ? height + "," + width : String(height));
    };
    new ResizeObserver(resize).observe(main);
    resize();
  } catch {
    port.postMessage("error");
  }
}, { once: true });
