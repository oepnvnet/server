package datenbank

// RadolanZelleSQL ist derselbe Ausdruck für ClickHouse (Spalten lat und lon in Grad); er liefert die Zelle als Zahl,
// außerhalb des Rasters einen Wert, den keine Zelle hat. Abfragen verbinden damit Halte und umwelt_punkt (ort ist die
// Zelle als Text). Gleich gerechnet wie umwelt.RadolanZelle.
const RadolanZelleSQL = `if(` +
	`(6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622) BETWEEN 0 AND 899.999 AND ` +
	`(-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447) BETWEEN 0 AND 899.999, ` +
	`toUInt32(floor(-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447)) * 900 + ` +
	`toUInt32(floor(6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622)), 4294967295)`
