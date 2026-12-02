import qrcode from "qrcode-generator";

const SVG_NS = "http://www.w3.org/2000/svg";

/**
 * Generates an accessible, crisp inline SVG QR code without runtime network requests.
 */
export function createQRCodeSVG(value: string): SVGSVGElement {
  const qr = qrcode(0, "M");
  qr.addData(value);
  qr.make();

  const count = qr.getModuleCount();
  const quietZone = 2;
  const size = count + quietZone * 2;

  const svg = document.createElementNS(SVG_NS, "svg");
  svg.setAttribute("viewBox", `0 0 ${size} ${size}`);
  svg.setAttribute("width", "180");
  svg.setAttribute("height", "180");
  svg.setAttribute("shape-rendering", "crispEdges");
  svg.setAttribute("role", "img");
  svg.setAttribute("aria-label", `QR code for ${value}`);
  svg.classList.add("lan-qr-svg");

  const bg = document.createElementNS(SVG_NS, "rect");
  bg.setAttribute("width", String(size));
  bg.setAttribute("height", String(size));
  bg.setAttribute("fill", "#ffffff");
  svg.appendChild(bg);

  let d = "";
  for (let row = 0; row < count; row++) {
    for (let col = 0; col < count; col++) {
      if (qr.isDark(row, col)) {
        d += `M${col + quietZone},${row + quietZone}h1v1h-1z`;
      }
    }
  }

  const path = document.createElementNS(SVG_NS, "path");
  path.setAttribute("d", d);
  path.setAttribute("fill", "#11141c");
  svg.appendChild(path);

  return svg;
}
