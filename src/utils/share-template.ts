import Handlebars from "handlebars"

Handlebars.registerHelper("dateLocaleString", (date: Date) => {
  return new Date(date).toLocaleString()
})

Handlebars.registerHelper("add", (a: any, b: any) => {
  return a + b
})

Handlebars.registerHelper("eq", (a: any, b: any) => {
  return a === b
})

Handlebars.registerHelper("less", (a: any, b: any) => {
  return a < b
})

Handlebars.registerHelper("and", (a: boolean, b: boolean) => {
  return a && b
})

Handlebars.registerHelper("or", (a: boolean, b: boolean) => {
  return a || b
})

Handlebars.registerHelper("not", (v: boolean) => {
  return !v
})

Handlebars.registerHelper("filename", (path: string) => {
  return path.indexOf("/") === -1 ? path : path.slice(path.lastIndexOf("/") + 1)
})

export const matchTemplate = (
  templateStr: string,
  data: { [key: string]: any },
) => {
  // Share summaries are copied as plain text, including the exact share code.
  const template = Handlebars.compile(templateStr, { noEscape: true })
  return template(data)
}
