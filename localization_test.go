package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRussianInterface(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{
		`<html lang="ru">`,
		"Управление серверами",
		"Установить сервер",
		"Завершить принудительно",
		"Сохранить настройки",
		"Восстановить копию",
		"Ошибка",
		"Ожидает перезапуска",
		"Рабочее пространство",
		"Сохранить конфигурацию",
		"Интервал копирования (часы)",
		"Память основного процесса",
		"Обновить сервер",
		"Вернуть предыдущий JAR",
		"Продолжить",
		"Последние измерения",
		"Удалить архив",
 "Подготовить обновление",
 "Последние измерения",
 "Сохранено",
 "Публичный доступ",
 "Открыть игровой доступ",
 "Проверить внешний адрес",
	} {
		if !strings.Contains(string(b), phrase) {
			t.Fatalf("отсутствует текст интерфейса: %s", phrase)
		}
	}
	for _, phrase := range []string{"Server workspace", "Force stop may lose game data", "No completed backups.", "Latest stable"} {
		if strings.Contains(string(b), phrase) {
			t.Fatalf("остался английский текст: %s", phrase)
		}
	}
}

func TestRussianAPIErrors(t *testing.T) {
	a := App{token: "secret"}
	w := httptest.NewRecorder()
	a.api(w, httptest.NewRequest("GET", "/api/servers", nil))
	if w.Code != 403 || !strings.Contains(w.Body.String(), "Доступ запрещён") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(&a, "GET", "/api/unknown", "")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "Ресурс не найден") {
		t.Fatal(w.Code, w.Body.String())
	}
}
