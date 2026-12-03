package testfixture

import (
	"fmt"
	"strings"
	"testing"
)

type content struct{ strings.Builder }
type run struct {
	font string
	size float64
	text string
}

func (c *content) text(x, y float64, font string, size float64, text string) {
	fmt.Fprintf(&c.Builder, "BT 1 0 0 1 %g %g Tm /%s %g Tf %s Tj ET\n", x, y, font, size, literal(text))
}

func (c *content) rich(x, y float64, runs ...run) {
	fmt.Fprintf(&c.Builder, "BT 1 0 0 1 %g %g Tm", x, y)
	for _, r := range runs {
		fmt.Fprintf(&c.Builder, " /%s %g Tf %s Tj", r.font, r.size, literal(r.text))
	}
	c.WriteString(" ET\n")
}

func standardDocument(modern bool, rotation int, pages ...string) []byte {
	var p pdfFile
	p.add("<< /Type /Catalog /Pages 2 0 R >>")
	var kids strings.Builder
	packed := []int{2}
	for i := range pages {
		id := 7 + 2*i
		fmt.Fprintf(&kids, " %d 0 R", id)
		packed = append(packed, id)
	}
	p.add(fmt.Sprintf("<< /Type /Pages /Kids [%s ] /Count %d >>", kids.String(), len(pages)))
	p.add("<< /Font << /F1 4 0 R /F2 5 0 R /F3 6 0 R >> >>")
	p.add(font("Helvetica"))
	p.add(font("Helvetica-Bold"))
	p.add(font("Helvetica-Oblique"))
	box := "0 0 595.2756 841.8898"
	if rotation == 90 {
		box = "0 0 841.8898 595.2756"
	}
	for i, body := range pages {
		p.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Rotate %d /MediaBox [%s] /Resources 3 0 R /Contents %d 0 R >>", rotation, box, 8+2*i))
		p.add(stream("", []byte(body)))
	}
	if modern {
		return p.objectStream(packed...)
	}
	return p.bytes()
}

func nativeReport(modern bool) []byte {
	var first content
	first.text(48, 813.89, "F1", 8, "LABORATÓRIO DE EXTRAÇÃO | DOCUMENTO DE EXEMPLO")
	first.text(48, 25, "F1", 8, "Documento sintético para validar o extrator")
	first.text(542.828, 25, "F1", 8, "1")
	first.text(48, 754.89, "F2", 24, "Extração de PDFs nativos")
	first.text(48, 711.89, "F2", 16, "1. Objetivo")
	first.text(48, 685.89, "F1", 11, "Este documento testa a leitura de texto nativo e sua conversão para Markdown. A extração deve")
	first.text(48, 669.89, "F1", 11, "preservar acentos, a ordem de leitura e o conteúdo de cada parágrafo.")
	first.rich(48, 623.89,
		run{"F1", 11, "O texto tem "},
		run{"F2", 11, "trechos em negrito"},
		run{"F1", 11, " e "},
		run{"F3", 11, "palavras em itálico"},
		run{"F1", 11, "."},
	)
	first.text(48, 575.89, "F2", 16, "2. Etapas de processamento")
	first.text(54, 547.89, "F1", 11, "•")
	first.text(69, 547.89, "F1", 11, "Ler os objetos e as fontes do PDF.")
	first.text(54, 523.89, "F1", 11, "•")
	first.text(69, 523.89, "F1", 11, "Reconstruir palavras, linhas e parágrafos.")
	first.text(54, 499.89, "F1", 11, "•")
	first.text(69, 499.89, "F1", 11, "Gerar Markdown e posições em JSON.")
	first.text(48, 440.89, "F2", 16, "3. Critérios de aceitação")
	first.text(54, 412.89, "F1", 11, "1.")
	first.text(72, 412.89, "F1", 11, "Manter as palavras originais.")
	first.text(54, 388.89, "F1", 11, "2.")
	first.text(72, 388.89, "F1", 11, "Preservar a hierarquia dos títulos.")
	first.text(54, 364.89, "F1", 11, "3.")
	first.text(72, 364.89, "F1", 11, "Relatar recursos ainda não suportados.")
	var second content
	second.text(48, 813.89, "F1", 8, "LABORATÓRIO DE EXTRAÇÃO | DOCUMENTO DE EXEMPLO")
	second.text(48, 25, "F1", 8, "Documento sintético para validar o extrator")
	second.text(542.828, 25, "F1", 8, "2")
	second.text(48, 754.89, "F2", 16, "4. Continuidade entre páginas")
	second.text(48, 726.89, "F1", 11, "A segunda página mantém o mesmo cabeçalho e rodapé. Esses elementos recorrentes são")
	second.text(48, 710.89, "F1", 11, "informação de apresentação; o corpo do documento deve continuar em ordem.")
	second.text(48, 644.89, "F2", 16, "5. Caracteres e conteúdo literal")
	second.text(48, 616.89, "F1", 11, "Ação, coração, manhã, órgão, educação, informações, avó e útil. O valor de exemplo é R$ 1.234,56.")
	second.text(48, 600.89, "F1", 11, "A sequência q e s a deve permanecer intacta.")
	second.text(48, 552.89, "F1", 11, "Texto literal: a_b, x * y e [exemplo]. O gerador de Markdown deve escapar a pontuação quando ela")
	second.text(48, 536.89, "F1", 11, "não representar formatação do documento.")
	return standardDocument(modern, 0, first.String(), second.String())
}

func nativeColumns() []byte {
	var body content
	body.text(48, 776.89, "F2", 23, "DOCUMENTO EM DUAS COLUNAS")
	body.text(48, 750.89, "F1", 10, "A coluna esquerda deve ser lida por inteiro antes da coluna direita.")
	body.text(48, 691.89, "F2", 15, "Coluna esquerda")
	body.text(48, 663.89, "F1", 10.5, "Primeiro bloco: o leitor começa aqui. Este")
	body.text(48, 647.89, "F1", 10.5, "parágrafo ocupa várias linhas, mas pertence")
	body.text(48, 631.89, "F1", 10.5, "somente à coluna esquerda.")
	body.text(48, 595.89, "F1", 10.5, "Segundo bloco: a extração não deve intercalar")
	body.text(48, 579.89, "F1", 10.5, "as linhas desta coluna com as linhas que estão")
	body.text(48, 563.89, "F1", 10.5, "à direita.")
	body.text(48, 527.89, "F1", 10.5, "Fim da coluna esquerda. Agora pode começar a")
	body.text(48, 511.89, "F1", 10.5, "leitura da outra coluna.")
	body.text(322, 691.89, "F2", 15, "Coluna direita")
	body.text(322, 663.89, "F1", 10.5, "Somente depois da coluna esquerda, este")
	body.text(322, 647.89, "F1", 10.5, "trecho deve aparecer no Markdown. O")
	body.text(322, 631.89, "F1", 10.5, "conteúdo mantém sua sequência lógica.")
	body.text(322, 595.89, "F1", 10.5, "A ordem no fluxo interno do PDF não substitui a")
	body.text(322, 579.89, "F1", 10.5, "análise das posições. Esta é uma página")
	body.text(322, 563.89, "F1", 10.5, "sintética de duas colunas.")
	body.text(322, 527.89, "F1", 10.5, "Fim da coluna direita. A página foi extraída por")
	body.text(322, 511.89, "F1", 10.5, "completo.")
	return standardDocument(false, 0, body.String())
}

func nativeRotation() []byte {
	var body content
	body.WriteString("q 0 1 -1 0 841.8898 0 cm\n")
	body.text(48, 771.89, "F2", 22, "Página com rotação declarada")
	body.text(48, 735.89, "F1", 12, "A orientação de leitura deve acompanhar a página.")
	body.WriteString("Q\n")
	return standardDocument(false, 90, body.String())
}

func nativeTable() []byte {
	var body content
	body.text(48, 771.89, "F2", 23, "Tabela de verificação")
	body.text(48, 736.89, "F1", 11, "Tabela simples com três colunas, cabeçalho em negrito e três linhas de dados.")
	body.text(58, 674.89, "F2", 11, "Etapa")
	body.text(286, 674.89, "F2", 11, "Estado")
	body.text(438, 674.89, "F2", 11, "Exemplos")
	body.text(58, 645.89, "F1", 11, "Texto nativo")
	body.text(286, 645.89, "F1", 11, "Verificado")
	body.text(438, 645.89, "F1", 11, "8")
	body.text(58, 616.89, "F1", 11, "Ordem de leitura")
	body.text(286, 616.89, "F1", 11, "Verificado")
	body.text(438, 616.89, "F1", 11, "2")
	body.text(58, 587.89, "F1", 11, "Markdown")
	body.text(286, 587.89, "F1", 11, "Em revisão")
	body.text(438, 587.89, "F1", 11, "3")
	return standardDocument(false, 0, body.String())
}

func nativeForm() []byte {
	var body, inside content
	body.text(48, 771.89, "F2", 23, "Recursos e transformações")
	inside.text(14, 49, "F2", 14, "Texto dentro de um Form XObject")
	inside.text(14, 24, "F1", 11, "Ação e precisão em uma região reutilizável.")
	body.WriteString("q 1 0 0 1 48 652 cm /Fixture Do Q\nq 1 0 0 1 48 522 cm /Fixture Do Q\n")
	var p pdfFile
	p.add("<< /Type /Catalog /Pages 2 0 R >>")
	p.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	p.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> /XObject << /Fixture 6 0 R >> >> /Contents 7 0 R >>")
	p.add(font("Helvetica"))
	p.add(font("Helvetica-Bold"))
	p.add(stream("/Type /XObject /Subtype /Form /BBox [0 0 460 78] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> >>", []byte(inside.String())))
	p.add(stream("", []byte(body.String())))
	return p.bytes()
}

// MarginalPDF places a rotated margin beside an independently ordered form.
func MarginalPDF(t testing.TB) string {
	t.Helper()
	var c content
	c.text(60, 750, "F2", 18, "SENTENÇA DE EXEMPLO")
	c.text(60, 707, "F1", 11, "Processo 000123-45.2026.8.26.0001")
	c.text(60, 670, "F1", 11, "Vistos os dados do exemplo.")
	c.text(60, 640, "F1", 11, "O pedido de demonstração foi aceito.")
	c.WriteString("q 0 1 -1 0 565 100 cm\n")
	c.text(0, 0, "F1", 8, "Autenticação de exemplo DEMO-7K9")
	c.WriteString("Q\n")
	return writeTemp(t, "margin.pdf", standardDocument(false, 0, c.String()))
}
